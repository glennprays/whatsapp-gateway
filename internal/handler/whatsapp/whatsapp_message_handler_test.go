package whatsapp_handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	customLog "github.com/glennprays/log"
	"github.com/glennprays/whatsapp-gateway/config"
	waDomain "github.com/glennprays/whatsapp-gateway/domain/whatsapp"
	"github.com/glennprays/whatsapp-gateway/internal/contextkeys"
	whatsapp_usecase "github.com/glennprays/whatsapp-gateway/internal/usecase/whatsapp"
	"github.com/glennprays/whatsapp-gateway/internal/whatsapp"
	"github.com/glennprays/whatsapp-gateway/pkg/ratelimiter"
	"github.com/gofiber/fiber/v2"
)

type stubSendManager struct{ whatsapp.Manager }

func (stubSendManager) SendTextMessage(ctx context.Context, traceID, phoneNumber, to, message string, msgCtx *waDomain.MessageContext) (string, error) {
	return "MSG1", nil
}

// TestSendTextPacedOutSetsRetryAfter: a paced-out direct send returns 429 with
// the unchanged body and a Retry-After header equal to the number in it.
func TestSendTextPacedOutSetsRetryAfter(t *testing.T) {
	logger, err := customLog.New(customLog.Config{Service: "test", Env: "development", Level: customLog.ErrorLevel, Output: customLog.OutputStdout})
	if err != nil {
		t.Fatal(err)
	}
	pacer := ratelimiter.NewPacer(ratelimiter.PacerConfig{Enabled: true, Mode: "reject", AccountRate: 0.01, AccountBurst: 1}, nil)
	uc := whatsapp_usecase.NewWhatsappMessageUsecase(stubSendManager{}, logger, nil, nil, nil, nil, &config.Config{}, pacer)
	h := NewWhatsappMessageHandler(uc, logger)

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(string(contextkeys.PhoneNumber), "628111")
		return c.Next()
	})
	app.Post("/message/text", h.SendTextMessage)

	send := func() *http.Response {
		req := httptest.NewRequest("POST", "/message/text", strings.NewReader(`{"chat":"628222","message":"hi"}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	if resp := send(); resp.StatusCode != http.StatusOK {
		t.Fatalf("first send status = %d", resp.StatusCode)
	}
	resp := send()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, body %s", resp.StatusCode, body)
	}
	m := regexp.MustCompile(`^\{"code":429,"error":"rate limited; retry after (\d+)s"\}$`).FindSubmatch(body)
	if m == nil {
		t.Fatalf("body = %s", body)
	}
	if got := resp.Header.Get("Retry-After"); got != string(m[1]) {
		t.Fatalf("Retry-After = %q, want %s", got, m[1])
	}
}
