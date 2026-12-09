package httperror

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	errDomain "github.com/glennprays/whatsapp-gateway/domain/error"
	"github.com/gofiber/fiber/v2"
)

// TestAPIError_JSONShape locks the wire contract: an error body must serialize as
// the documented ErrorResponse {"error","code"} (openapi.yaml), NOT the Go field
// names {"Status","Message"}. Clients (the SDK) decode "error"/"code"; a regression
// to tagless fields would silently blank every error message on the wire.
func TestAPIError_JSONShape(t *testing.T) {
	b, err := json.Marshal(APIError{Status: 404, Message: "group not found"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["error"] != "group not found" {
		t.Errorf(`want "error":"group not found", got %v (body=%s)`, m["error"], b)
	}
	if code, _ := m["code"].(float64); int(code) != 404 {
		t.Errorf(`want "code":404, got %v (body=%s)`, m["code"], b)
	}
	if _, leaked := m["Message"]; leaked {
		t.Errorf("tagless Go field leaked to the wire: %s", b)
	}
}

// TestFromError_MapsDomainStatus spot-checks the domain-error → HTTP-status mapping
// that feeds the code field.
func TestFromError_MapsDomainStatus(t *testing.T) {
	cases := map[error]int{
		errDomain.NewError(errDomain.ErrNotFound, errors.New("x")):        404,
		errDomain.NewError(errDomain.ErrForbidden, errors.New("x")):       403,
		errDomain.NewError(errDomain.ErrTooManyRequests, errors.New("x")): 429,
		errDomain.NewError(errDomain.ErrGone, errors.New("x")):            410,
	}
	for in, want := range cases {
		if got := FromError(in); got.Status != want {
			t.Errorf("FromError(%v).Status = %d, want %d", in, got.Status, want)
		}
	}
}

func TestFromErrorCarriesRetryAfter(t *testing.T) {
	err := errDomain.NewError(errDomain.ErrTooManyRequests,
		&errDomain.RetryAfterError{Msg: "rate limited; retry after 7s", After: 7 * time.Second})
	e := FromError(err)
	if e.Status != 429 || e.Message != "rate limited; retry after 7s" || e.RetryAfterSeconds != 7 {
		t.Fatalf("FromError = %+v", e)
	}
	b, _ := json.Marshal(e)
	if string(b) != `{"code":429,"error":"rate limited; retry after 7s"}` {
		t.Fatalf("body = %s (RetryAfterSeconds must not serialize)", b)
	}
}

func writeVia(t *testing.T, err error) *http.Response {
	t.Helper()
	app := fiber.New()
	app.Get("/", func(c *fiber.Ctx) error { return Write(c, err) })
	resp, e := app.Test(httptest.NewRequest("GET", "/", nil))
	if e != nil {
		t.Fatal(e)
	}
	return resp
}

func TestWriteSetsRetryAfterHeader(t *testing.T) {
	resp := writeVia(t, errDomain.NewError(errDomain.ErrTooManyRequests,
		&errDomain.RetryAfterError{Msg: "rate limited; retry after 3s", After: 3 * time.Second}))
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") != "3" {
		t.Fatalf("status %d Retry-After %q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	if string(body) != `{"code":429,"error":"rate limited; retry after 3s"}` {
		t.Fatalf("body = %s", body)
	}
}

func TestWriteLeavesOtherErrorsUnchanged(t *testing.T) {
	cases := []struct {
		err  error
		want string
		code int
	}{
		{errDomain.NewError(errDomain.ErrBadRequest, errors.New("bad chat")), `{"code":400,"error":"bad chat"}`, 400},
		{errDomain.NewError(errDomain.ErrNotFound, errors.New("group not found")), `{"code":404,"error":"group not found"}`, 404},
		{errDomain.NewError(errDomain.ErrConflict, errors.New("not logged in")), `{"code":409,"error":"not logged in"}`, 409},
		{errors.New("boom"), `{"code":500,"error":"boom"}`, 500},
		{errDomain.NewError(errDomain.ErrTooManyRequests, errors.New("reach-out timelock")), `{"code":429,"error":"reach-out timelock"}`, 429},
	}
	for _, tc := range cases {
		resp := writeVia(t, tc.err)
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != tc.code || string(body) != tc.want || resp.Header.Get("Retry-After") != "" {
			t.Fatalf("got %d %s Retry-After=%q, want %d %s", resp.StatusCode, body, resp.Header.Get("Retry-After"), tc.code, tc.want)
		}
	}
}
