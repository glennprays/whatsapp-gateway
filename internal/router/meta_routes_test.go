package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/glennprays/whatsapp-gateway/config"
	"github.com/glennprays/whatsapp-gateway/internal/middleware"
	"github.com/glennprays/whatsapp-gateway/pkg/auth"
	"github.com/gofiber/fiber/v2"
)

func metaApp(t *testing.T, allowlist string) (*fiber.App, string) {
	t.Helper()
	cfg := &config.Config{AppVersion: "0.17.0", WebhookPrivateAllowlist: allowlist}
	if err := cfg.ApplyWebhookPrivateAllowlist(); err != nil {
		t.Fatal(err)
	}
	dur := time.Hour
	jm := auth.NewJWTManager("test-secret", "test", &dur)
	tok, err := jm.GenerateTokens("628111")
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	initMetaRoutes(app, cfg, middleware.NewAuthMiddleware(jm))
	return app, tok
}

func getMeta(t *testing.T, app *fiber.App, tok string) (*http.Response, map[string]any) {
	t.Helper()
	req := httptest.NewRequest("GET", "/meta", nil)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp, body
}

func TestMetaRequiresAuth(t *testing.T) {
	app, _ := metaApp(t, "")
	resp, _ := getMeta(t, app, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
}

func featureList(body map[string]any) string {
	var out []string
	for _, f := range body["features"].([]any) {
		out = append(out, f.(string))
	}
	return strings.Join(out, ",")
}

func TestMetaListsFeatures(t *testing.T) {
	app, tok := metaApp(t, "parley")
	resp, body := getMeta(t, app, tok)
	if resp.StatusCode != http.StatusOK || body["name"] != "waga" || body["version"] != "0.17.0" {
		t.Fatalf("status %d body %v", resp.StatusCode, body)
	}
	want := "event.message.from_me,incoming.reply_to,media.hosted,incoming.kinds,webhook.signature_v2,send.retry_after,webhook.private_allowlist"
	if got := featureList(body); got != want {
		t.Fatalf("features = %s, want %s", got, want)
	}
}

func TestMetaOmitsAllowlistFeatureWhenEmpty(t *testing.T) {
	app, tok := metaApp(t, "")
	_, body := getMeta(t, app, tok)
	if got := featureList(body); strings.Contains(got, "webhook.private_allowlist") || strings.Count(got, ",") != 5 {
		t.Fatalf("features = %s", got)
	}
}
