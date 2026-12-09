package router

import (
	"github.com/glennprays/whatsapp-gateway/config"
	"github.com/glennprays/whatsapp-gateway/domain/meta"
	"github.com/glennprays/whatsapp-gateway/internal/middleware"
	"github.com/gofiber/fiber/v2"
)

// metaResponse is the GET /meta body: build identity and active features.
type metaResponse struct {
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Features []string `json:"features"`
}

// initMetaRoutes registers GET /meta behind JWT, like the other account routes.
func initMetaRoutes(r fiber.Router, cfg *config.Config, authMw *middleware.AuthMiddleware) {
	r.Get("/meta", authMw.JWTAuthentication(), func(c *fiber.Ctx) error {
		return c.JSON(metaResponse{
			Name:     "waga",
			Version:  cfg.AppVersion,
			Features: meta.Features(cfg.WebhookTargetPolicy() != nil),
		})
	})
}
