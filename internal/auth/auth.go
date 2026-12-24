package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"github.com/zibbp/ganymede/ent"
	entUser "github.com/zibbp/ganymede/ent/user"
	"github.com/zibbp/ganymede/internal/api_key"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/database"
	"github.com/zibbp/ganymede/internal/user"
	"github.com/zibbp/ganymede/internal/utils"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/oauth2"
)

type Service struct {
	Store *database.Database
	OAuth struct {
		Provider *oidc.Provider
		Config   oauth2.Config
	}
	EnvConfig *config.EnvConfig
}

func NewService(store *database.Database, envConfig *config.EnvConfig) *Service {
	ctx := context.Background()
	env := config.GetEnvConfig()

	if env.OAuthEnabled {
		// Fetch environment variables
		providerURL := env.OAuthProviderURL
		oauthClientID := env.OAuthClientID
		oauthClientSecret := env.OAuthClientSecret
		oauthRedirectURL := env.OAuthRedirectURL
		if providerURL == "" || oauthClientID == "" || oauthClientSecret == "" || oauthRedirectURL == "" {
			log.Fatal().Msg("missing environment variables for oauth authentication")
		}
		provider, err := oidc.NewProvider(context.Background(), providerURL)
		if err != nil {
			log.Fatal().Err(err).Msg("error creating oauth provider")
		}

		config := oauth2.Config{
			ClientID:     oauthClientID,
			ClientSecret: oauthClientSecret,
			RedirectURL:  oauthRedirectURL,
			Endpoint:     provider.Endpoint(),
			Scopes: []string{
				oidc.ScopeOpenID,
				"profile",
				"groups",
			},
		}

		err = FetchJWKS(ctx)
		if err != nil {
			log.Fatal().Err(err).Msg("error fetching jwks")
		}

		return &Service{
			Store: store,
			OAuth: struct {
				Provider *oidc.Provider
				Config   oauth2.Config
			}{
				Provider: provider,
				Config:   config,
			},
			EnvConfig: envConfig,
		}
	} else {
		return &Service{Store: store}
	}
}

// bcryptMaxPasswordBytes is bcrypt's hard input limit.
const bcryptMaxPasswordBytes = 72

var dummyPasswordHash = sync.OnceValue(func() []byte {
	hash, _ := bcrypt.GenerateFromPassword([]byte("ganymede-dummy-password-not-used"), 14)
	return hash
})

// ErrPasswordTooLong indicates a plaintext password exceeds bcrypt's limit.
var ErrPasswordTooLong = fmt.Errorf("password must be at most %d bytes", bcryptMaxPasswordBytes)

// ErrRegistrationDisabled indicates self-registration is turned off.
var ErrRegistrationDisabled = errors.New("registration is disabled")

// ErrTooManyRequests is returned when the bcrypt concurrency limiter is full.
var ErrTooManyRequests = errors.New("too many authentication requests, try again shortly")

var bcryptSemaphore = make(chan struct{}, 4)

func acquireBcrypt(ctx context.Context) error {
	select {
	case bcryptSemaphore <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	default:
		return ErrTooManyRequests
	}
}

func releaseBcrypt() { <-bcryptSemaphore }

func validatePasswordLength(password string) error {
	if len([]byte(password)) > bcryptMaxPasswordBytes {
		return ErrPasswordTooLong
	}
	return nil
}

func (s *Service) Register(ctx context.Context, user user.User) (*ent.User, error) {
	if !config.Get().RegistrationEnabled {
		return nil, ErrRegistrationDisabled
	}
	if err := validatePasswordLength(user.Password); err != nil {
		return nil, err
	}
	// Reserve the system:api username so a malicious actor can't
	// pre-register the row that EnsureSystemUser later expects to find.
	// If they could, the system user the API key middleware injects on
	// every request would be theirs (with whatever password they set);
	// any audit attribution and any role-based check involving the
	// system user would point at the attacker's account.
	//
	// Case-fold so "System:API" / "SYSTEM:api" etc. don't sneak past:
	// Postgres unique constraints are case-sensitive, so the attacker
	// couldn't shadow the real row, but they could still create an
	// audit-confusing lookalike entry. EqualFold removes that ambiguity.
	if strings.EqualFold(user.Username, api_key.SystemUserUsername) {
		return nil, fmt.Errorf("user already exists")
	}
	// hash password
	if err := acquireBcrypt(ctx); err != nil {
		return nil, err
	}
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(user.Password), 14)
	releaseBcrypt()
	if err != nil {
		return nil, fmt.Errorf("error hashing password: %v", err)
	}

	u, err := s.Store.Client.User.Create().SetUsername(user.Username).SetPassword(string(hashedPassword)).Save(ctx)
	if err != nil {
		if _, ok := err.(*ent.ConstraintError); ok {
			return nil, fmt.Errorf("user already exists")
		}
		return nil, fmt.Errorf("error creating user: %v", err)
	}
	return u, nil
}

func (s *Service) Login(ctx context.Context, uDto user.User) (*ent.User, error) {
	if err := validatePasswordLength(uDto.Password); err != nil {
		// Treat over-long input as invalid credentials, still paying bcrypt cost
		// so it cannot be distinguished from a wrong password.
		if acquireErr := acquireBcrypt(ctx); acquireErr != nil {
			return nil, acquireErr
		}
		_ = bcrypt.CompareHashAndPassword(dummyPasswordHash(), []byte("invalid-password"))
		releaseBcrypt()
		return nil, fmt.Errorf("invalid credentials")
	}
	u, err := s.Store.Client.User.Query().Where(entUser.Username(uDto.Username)).Only(ctx)
	if err != nil {
		// Keep timing uniform for unknown usernames so login cannot be used to
		// enumerate accounts.
		if acquireErr := acquireBcrypt(ctx); acquireErr != nil {
			return nil, acquireErr
		}
		_ = bcrypt.CompareHashAndPassword(dummyPasswordHash(), []byte(uDto.Password))
		releaseBcrypt()
		return nil, fmt.Errorf("invalid credentials")
	}
	if err := acquireBcrypt(ctx); err != nil {
		return nil, err
	}
	compareErr := bcrypt.CompareHashAndPassword([]byte(u.Password), []byte(uDto.Password))
	releaseBcrypt()
	if compareErr != nil {
		return nil, fmt.Errorf("invalid credentials")
	}

	// uDto = user.User{
	// 	ID:       u.ID,
	// 	Username: u.Username,
	// 	Role:     u.Role,
	// }

	// // generate access token
	// accessToken, exp, err := generateJWTToken(&uDto, time.Now().Add(1*time.Hour), []byte(GetJWTSecret()))
	// if err != nil {
	// 	return nil, fmt.Errorf("error generating access token: %v", err)
	// }

	// // set access token cookie
	// setTokenCookie(c, accessTokenCookieName, accessToken, exp)

	// // generate refresh token
	// refreshToken, exp, err := generateJWTToken(&uDto, time.Now().Add(30*24*time.Hour), []byte(GetJWTRefreshSecret()))
	// if err != nil {
	// 	return nil, fmt.Errorf("error generating refresh token: %v", err)
	// }

	// // set refresh token cookie
	// setTokenCookie(c, refreshTokenCookieName, refreshToken, exp)

	return u, nil
}

func (s *Service) ChangePassword(ctx context.Context, userId uuid.UUID, oldPassword, newPassword string) (*ent.User, error) {
	// sanity check
	if oldPassword == newPassword {
		return nil, fmt.Errorf("new password must be different from old password")
	}
	if err := validatePasswordLength(newPassword); err != nil {
		return nil, err
	}

	// fetch user
	u, err := s.Store.Client.User.Query().Where(entUser.ID(userId)).Only(ctx)
	if err != nil {
		return nil, fmt.Errorf("error getting user: %v", err)
	}

	// validate old password is correct
	if err := acquireBcrypt(ctx); err != nil {
		return nil, err
	}
	err = bcrypt.CompareHashAndPassword([]byte(u.Password), []byte(oldPassword))
	releaseBcrypt()
	if err != nil {
		return nil, fmt.Errorf("invalid credentials")
	}

	if err := acquireBcrypt(ctx); err != nil {
		return nil, err
	}
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(newPassword), 14)
	releaseBcrypt()
	if err != nil {
		return nil, fmt.Errorf("error hashing password: %v", err)
	}

	updated, err := u.Update().
		SetPassword(string(hashedPassword)).
		AddSessionGeneration(1).
		Save(ctx)
	if err != nil {
		return nil, fmt.Errorf("error changing password: %v", err)
	}

	return updated, nil
}

// OAuthUserCheck checks if the user from an OIDC flow needs to be created or updated.
func (s *Service) OAuthUserCheck(ctx context.Context, userClaims OIDCCLaims) (*ent.User, error) {
	log.Debug().Msgf("Checking if OAuth user exists: %v", userClaims.PreferredUsername)
	if strings.TrimSpace(userClaims.Sub) == "" {
		return nil, fmt.Errorf("OIDC subject (sub) claim is required")
	}

	// Reservation guard: an OIDC claim of "system:api" (or any
	// case-variation) would, without this check, create or rename a
	// user to the reserved system username — bypassing the Register
	// guard via the OAuth flow. Reject the login outright; the IdP
	// admin should rename the offending account or reconfigure the
	// preferred_username claim.
	if strings.EqualFold(userClaims.PreferredUsername, api_key.SystemUserUsername) {
		return nil, fmt.Errorf("preferred_username %q is reserved", userClaims.PreferredUsername)
	}

	// Check if user exists
	user, err := s.Store.Client.User.Query().Where(entUser.Sub(userClaims.Sub)).Only(ctx)
	if err != nil {
		if !ent.IsNotFound(err) {
			return nil, fmt.Errorf("failed to query user: %w", err)
		}

		log.Debug().Msgf("OAuth user not found, creating user: %v", userClaims.PreferredUsername)

		// Determine role from groups for newly created users.
		// If no mapped role is present, default to user.
		role, ok := roleFromGroups(userClaims.Groups)
		if !ok {
			role = utils.UserRole
		}

		createdUser, err := s.Store.Client.User.Create().
			SetSub(userClaims.Sub).
			SetUsername(userClaims.PreferredUsername).
			SetRole(role).
			SetOauth(true).
			Save(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to create user: %w", err)
		}
		return createdUser, nil
	}

	// Always keep username in sync with OIDC claim.
	update := s.Store.Client.User.UpdateOne(user).SetUsername(userClaims.PreferredUsername)

	// Keep provider-managed roles in sync in both directions so removing a
	// user from an IdP admin group revokes the Ganymede role on next login.
	role, ok := roleFromGroups(userClaims.Groups)
	if !ok {
		role = utils.UserRole
	}
	update = update.SetRole(role)

	updatedUser, err := update.Save(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to update user: %w", err)
	}

	return updatedUser, nil
}

func roleFromGroups(groups []string) (utils.Role, bool) {
	for _, group := range groups {
		var groupRole string
		switch {
		case strings.HasPrefix(group, "ganymede-"):
			groupRole = strings.TrimPrefix(group, "ganymede-")
		case strings.HasPrefix(group, "ganymede_"):
			groupRole = strings.TrimPrefix(group, "ganymede_")
		default:
			continue
		}
		if !utils.IsValidRole(groupRole) {
			continue
		}

		log.Debug().Msgf("Found Ganymede role in user group %v", group)
		return utils.Role(groupRole), true
	}

	return "", false
}
