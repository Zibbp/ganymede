package http

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/zibbp/ganymede/ent"
	internalAuth "github.com/zibbp/ganymede/internal/auth"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/user"
)

type AuthService interface {
	Register(ctx context.Context, userDto user.User) (*ent.User, error)
	Login(ctx context.Context, userDto user.User) (*ent.User, error)
	ChangePassword(ctx context.Context, userId uuid.UUID, oldPassword, newPassword string) (*ent.User, error)
	OAuthRedirect(c echo.Context) error
	OAuthCallback(c echo.Context) (*ent.User, error)
}

type RegisterRequest struct {
	Username string `json:"username" validate:"required,min=3,max=50"`
	Password string `json:"password" validate:"required,min=8,max=72"`
}

type LoginRequest struct {
	Username string `json:"username" validate:"required"`
	Password string `json:"password" validate:"required"`
}

type ChangePasswordRequest struct {
	OldPassword        string `json:"old_password" validate:"required"`
	NewPassword        string `json:"new_password" validate:"required,min=8,max=72"`
	ConfirmNewPassword string `json:"confirm_new_password" validate:"required,eqfield=NewPassword"`
}

// Register godoc
//
//	@Summary		Register a user
//	@Description	Register a user (does not log in)
//	@Tags			auth
//	@Accept			json
//	@Produce		json
//	@Param			register	body		RegisterRequest	true	"Register"
//	@Success		200			{object}	ent.User
//	@Failure		400			{object}	utils.ErrorResponse
//	@Failure		403			{object}	utils.ErrorResponse
//	@Failure		500			{object}	utils.ErrorResponse
//	@Router			/auth/register [post]
func (h *Handler) Register(c echo.Context) error {
	rr := new(RegisterRequest)
	if err := c.Bind(rr); err != nil {
		return ErrorResponse(c, http.StatusBadRequest, err.Error())
	}
	if err := c.Validate(rr); err != nil {
		return ErrorResponse(c, http.StatusBadRequest, err.Error())
	}

	userDto := user.User{
		Username: rr.Username,
		Password: rr.Password,
	}

	u, err := h.Service.AuthService.Register(c.Request().Context(), userDto)
	if err != nil {
		if errors.Is(err, internalAuth.ErrTooManyRequests) {
			return ErrorResponse(c, http.StatusTooManyRequests, err.Error())
		}
		if errors.Is(err, internalAuth.ErrPasswordTooLong) {
			return ErrorResponse(c, http.StatusBadRequest, err.Error())
		}
		if errors.Is(err, internalAuth.ErrRegistrationDisabled) {
			return ErrorResponse(c, http.StatusForbidden, err.Error())
		}
		return ErrorResponse(c, http.StatusInternalServerError, err.Error())
	}
	return SuccessResponse(c, u, "successfully registered")
}

// Login godoc
//
//	@Summary		Login a user
//	@Description	Login with a username and password and establish an HTTP-only session cookie. The session has a 30-day maximum lifetime and expires after 7 days of inactivity.
//	@Tags			auth
//	@Accept			json
//	@Produce		json
//	@Param			login	body		LoginRequest	true	"Login"
//	@Success		200		{object}	ent.User
//	@Failure		400		{object}	utils.ErrorResponse
//	@Failure		401		{object}	utils.ErrorResponse
//	@Failure		500		{object}	utils.ErrorResponse
//	@Router			/auth/login [post]
func (h *Handler) Login(c echo.Context) error {
	lr := new(LoginRequest)
	if err := c.Bind(lr); err != nil {
		return ErrorResponse(c, http.StatusBadRequest, err.Error())
	}
	if err := c.Validate(lr); err != nil {
		return ErrorResponse(c, http.StatusBadRequest, err.Error())
	}

	userDto := user.User{
		Username: lr.Username,
		Password: lr.Password,
	}

	u, err := h.Service.AuthService.Login(c.Request().Context(), userDto)
	if err != nil {
		if errors.Is(err, internalAuth.ErrTooManyRequests) {
			return ErrorResponse(c, http.StatusTooManyRequests, err.Error())
		}
		return ErrorResponse(c, http.StatusBadRequest, err.Error())
	}

	if err := h.SessionManager.RenewToken(c.Request().Context()); err != nil {
		return ErrorResponse(c, http.StatusInternalServerError, err.Error())
	}

	putSessionUser(c.Request().Context(), u.ID.String(), u.SessionGeneration)

	return SuccessResponse(c, u, "successfully logged in")
}

// Logout godoc
//
//	@Summary		Logout a user
//	@Description	Destroy the current interactive browser session. API keys are not accepted.
//	@Tags			auth
//	@Accept			json
//	@Produce		json
//	@Success		200	{object}	string
//	@Failure		500	{object}	utils.ErrorResponse
//	@Router			/auth/logout [post]
func (h *Handler) Logout(c echo.Context) error {
	if err := h.SessionManager.Destroy(c.Request().Context()); err != nil {
		return ErrorResponse(c, http.StatusInternalServerError, "error deleting session")
	}

	return SuccessResponse(c, "", "logged out")
}

// OAuthLogin godoc
//
//	@Summary		Login a user with OAuth
//	@Description	Start the OAuth login flow. A successful callback establishes an HTTP-only session cookie.
//	@Tags			auth
//	@Success		307	{string}	string	"Temporary Redirect"
//	@Failure		403	{object}	utils.ErrorResponse
//	@Failure		500	{object}	utils.ErrorResponse
//	@Router			/auth/oauth/login [get]
func (h *Handler) OAuthLogin(c echo.Context) error {
	env := config.GetEnvConfig()
	if !env.OAuthEnabled {
		return ErrorResponse(c, http.StatusForbidden, "OAuth is disabled")
	}
	// Redirect to OAuth provider
	err := h.Service.AuthService.OAuthRedirect(c)
	if err != nil {
		return ErrorResponse(c, http.StatusInternalServerError, err.Error())
	}
	return nil
}

// Me godoc
//
//	@Summary		Get current user
//	@Description	Get the user associated with the current interactive browser session. API keys are not accepted.
//	@Tags			auth
//	@Accept			json
//	@Produce		json
//	@Success		200	{object}	ent.User
//	@Failure		400	{object}	utils.ErrorResponse
//	@Failure		401	{object}	utils.ErrorResponse
//	@Failure		500	{object}	utils.ErrorResponse
//	@Router			/auth/me [get]
func (h *Handler) Me(c echo.Context) error {
	user := userFromContext(c)

	return SuccessResponse(c, user, "you")
}

// ChangePassword godoc
//
//	@Summary		Change password
//	@Description	Change the password for the user associated with the current interactive browser session. API keys are not accepted.
//	@Tags			auth
//	@Accept			json
//	@Produce		json
//	@Param			change-password	body		ChangePasswordRequest	true	"Change password"
//	@Success		200				{object}	string
//	@Failure		400				{object}	utils.ErrorResponse
//	@Failure		401				{object}	utils.ErrorResponse
//	@Failure		500				{object}	utils.ErrorResponse
//	@Router			/auth/change-password [post]
func (h *Handler) ChangePassword(c echo.Context) error {
	user := userFromContext(c)

	changePasswordRequest := new(ChangePasswordRequest)
	if err := c.Bind(changePasswordRequest); err != nil {
		return ErrorResponse(c, http.StatusBadRequest, err.Error())
	}
	if err := c.Validate(changePasswordRequest); err != nil {
		return ErrorResponse(c, http.StatusBadRequest, err.Error())
	}

	updatedUser, err := h.Service.AuthService.ChangePassword(c.Request().Context(), user.ID, changePasswordRequest.OldPassword, changePasswordRequest.NewPassword)
	if err != nil {
		if errors.Is(err, internalAuth.ErrTooManyRequests) {
			return ErrorResponse(c, http.StatusTooManyRequests, err.Error())
		}
		if errors.Is(err, internalAuth.ErrPasswordTooLong) {
			return ErrorResponse(c, http.StatusBadRequest, err.Error())
		}
		return ErrorResponse(c, http.StatusInternalServerError, err.Error())
	}
	if updatedUser == nil {
		return ErrorResponse(c, http.StatusInternalServerError, "password changed, but failed to load updated user")
	}

	// Revoke every existing session for this user, then rotate the current
	// session token so the user making the change stays signed in.
	if err := h.SessionManager.Iterate(c.Request().Context(), func(ctx context.Context) error {
		if h.SessionManager.GetString(ctx, "user_id") == user.ID.String() {
			return h.SessionManager.Destroy(ctx)
		}
		return nil
	}); err != nil {
		return ErrorResponse(c, http.StatusInternalServerError, "password changed, but failed to revoke existing sessions")
	}
	if err := h.SessionManager.RenewToken(c.Request().Context()); err != nil {
		return ErrorResponse(c, http.StatusInternalServerError, "password changed, but failed to rotate current session")
	}
	putSessionUser(c.Request().Context(), updatedUser.ID.String(), updatedUser.SessionGeneration)

	return SuccessResponse(c, "", "password changed")
}

// OAuthCallback godoc
//
//	@Summary		OAuth callback
//	@Description	Complete the OAuth login flow, establish an HTTP-only session cookie, and redirect to the frontend.
//	@Tags			auth
//	@Param			code	query		string	true	"OAuth authorization code"
//	@Param			state	query		string	true	"OAuth state"
//	@Success		302		{string}	string	"Found"
//	@Failure		500	{object}	utils.ErrorResponse
//	@Router			/auth/oauth/callback [get]
func (h *Handler) OAuthCallback(c echo.Context) error {
	if !config.GetEnvConfig().OAuthEnabled {
		return ErrorResponse(c, http.StatusForbidden, "OAuth is disabled")
	}
	user, err := h.Service.AuthService.OAuthCallback(c)
	if err != nil {
		return ErrorResponse(c, http.StatusInternalServerError, err.Error())
	}
	if user == nil {
		return ErrorResponse(c, http.StatusInternalServerError, "oauth callback returned nil user")
	}

	// Rotate the session token for OAuth logins just like password logins to
	// prevent session fixation.
	if err := h.SessionManager.RenewToken(c.Request().Context()); err != nil {
		return ErrorResponse(c, http.StatusInternalServerError, "failed to rotate session")
	}
	putSessionUser(c.Request().Context(), user.ID.String(), user.SessionGeneration)

	// redirect to frontend /oauth page to set state in frontend
	return c.Redirect(http.StatusFound, "/")
}
