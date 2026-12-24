package http

import (
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/utils"
)

// GetConfig godoc
//
//	@Summary		Get config
//	@Description	Get config
//	@Tags			config
//	@Accept			json
//	@Produce		json
//	@Success		200	{object}	config.Config
//	@Failure		500	{object}	utils.ErrorResponse
//	@Router			/config [get]
//	@Security		ApiKeyAuth
func (h *Handler) GetConfig(c echo.Context) error {
	return SuccessResponse(c, redactConfig(config.Get()), "config")
}

// UpdateConfig godoc
//
//	@Summary		Update config
//	@Description	Update config
//	@Tags			config
//	@Accept			json
//	@Produce		json
//	@Param			body	body		config.Config	true	"Config"
//	@Success		200		{object}	config.Config
//	@Failure		400		{object}	utils.ErrorResponse
//	@Failure		500		{object}	utils.ErrorResponse
//	@Router			/config [put]
//	@Security		ApiKeyAuth
func (h *Handler) UpdateConfig(c echo.Context) error {
	conf := new(config.Config)
	if err := c.Bind(conf); err != nil {
		return ErrorResponse(c, http.StatusBadRequest, err.Error())
	}

	if err := c.Validate(conf); err != nil {
		return ErrorResponse(c, http.StatusBadRequest, err.Error())
	}

	// The legacy notifications pointer is intentionally redacted from API
	// responses; it only exists for migration from config.json.
	current := config.Get()
	if current != nil {
		if conf.Parameters.TwitchToken == config.SecretMask {
			conf.Parameters.TwitchToken = current.Parameters.TwitchToken
		}
		for i := range conf.Livestream.Proxies {
			if conf.Livestream.Proxies[i].Header != config.SecretMask {
				continue
			}
			matched := false
			for _, oldProxy := range current.Livestream.Proxies {
				if oldProxy.URL == conf.Livestream.Proxies[i].URL &&
					oldProxy.ProxyType == conf.Livestream.Proxies[i].ProxyType {
					conf.Livestream.Proxies[i].Header = oldProxy.Header
					matched = true
					break
				}
			}
			if !matched {
				return ErrorResponse(c, http.StatusBadRequest, "proxy header must be re-entered when changing a proxy URL or type")
			}
		}
		if conf.Notifications == nil {
			conf.Notifications = current.Notifications
		}
	}
	if config.SensitiveSettingsChanged(current, conf) && !canManageSensitiveConfig(c) {
		return ErrorResponse(c, http.StatusForbidden, "administrator privileges are required to change sensitive configuration")
	}
	if err := config.ValidateConfig(conf); err != nil {
		return ErrorResponse(c, http.StatusBadRequest, err.Error())
	}

	// A critical threshold above the warning threshold would stop live
	// captures before archiving is paused.
	if conf.Archive.TempDirCriticalThresholdGB > conf.Archive.TempDirWarningThresholdGB {
		return ErrorResponse(c, http.StatusBadRequest, "temp_dir_critical_threshold_gb must not be greater than temp_dir_warning_threshold_gb")
	}

	err := config.UpdateConfig(conf)
	if err != nil {
		return ErrorResponse(c, http.StatusInternalServerError, err.Error())
	}
	return SuccessResponse(c, redactConfig(conf), "config updated")
}

func redactConfig(cfg *config.Config) *config.Config {
	if cfg == nil {
		return nil
	}
	out := *cfg
	if out.Parameters.TwitchToken != "" {
		out.Parameters.TwitchToken = config.SecretMask
	}
	if len(out.Livestream.Proxies) > 0 {
		proxies := make([]config.ProxyListItem, len(out.Livestream.Proxies))
		copy(proxies, out.Livestream.Proxies)
		for i := range proxies {
			if proxies[i].Header != "" {
				proxies[i].Header = config.SecretMask
			}
		}
		out.Livestream.Proxies = proxies
	}
	out.Notifications = nil
	return &out
}

func canManageSensitiveConfig(c echo.Context) bool {
	switch authMethod, _ := c.Get("auth_method").(string); authMethod {
	case authMethodAPIKey:
		scopes, _ := c.Get("api_key.scopes").(utils.ApiKeyScopes)
		return scopes.Includes(utils.ApiKeyScopeConfigAdmin)
	case authMethodLocal:
		u := userFromContext(c)
		return u != nil && roleSatisfies(u.Role, utils.AdminRole)
	default:
		return false
	}
}
