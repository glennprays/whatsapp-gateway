package httperror

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	errDomain "github.com/glennprays/whatsapp-gateway/domain/error"
	"github.com/gofiber/fiber/v2"
)

// APIError is the gateway's uniform error body. The json tags make it serialize
// as the documented ErrorResponse shape ({"error","code"}) — matching openapi.yaml
// and the middleware error handler — so every handler that returns
// c.JSON(httpErr) emits the same contract clients decode (code == HTTP status).
type APIError struct {
	Status  int    `json:"code"`
	Message string `json:"error"`
	// RetryAfterSeconds is sent as the Retry-After header (never in the body)
	// when the error carries a known wait (pacing, read budget).
	RetryAfterSeconds int `json:"-"`
}

func FromError(err error) APIError {
	var apiError APIError
	var svcError errDomain.Error

	if errors.As(err, &svcError) {
		apiError.Message = svcError.AppError().Error()
		var ra *errDomain.RetryAfterError
		if errors.As(svcError.AppError(), &ra) {
			apiError.RetryAfterSeconds = int(ra.After / time.Second)
		}
		svcErr := svcError.ServiceError()
		switch svcErr {
		case errDomain.ErrBadRequest:
			apiError.Status = http.StatusBadRequest
		case errDomain.ErrInternalFailure:
			apiError.Status = http.StatusInternalServerError
		case errDomain.ErrNotFound:
			apiError.Status = http.StatusNotFound
		case errDomain.ErrUnauthorized:
			apiError.Status = http.StatusUnauthorized
		case errDomain.ErrForbidden:
			apiError.Status = http.StatusForbidden
		case errDomain.ErrConflict:
			apiError.Status = http.StatusConflict
		case errDomain.ErrMethodNotAllowed:
			apiError.Status = http.StatusMethodNotAllowed
		case errDomain.ErrTooManyRequests:
			apiError.Status = http.StatusTooManyRequests
		case errDomain.ErrGone:
			apiError.Status = http.StatusGone
		case errDomain.ErrGatewayTimeout:
			apiError.Status = http.StatusGatewayTimeout
		}
	} else {
		apiError.Message = err.Error()
		apiError.Status = http.StatusInternalServerError
	}

	return apiError
}

// Write maps err to the uniform error body, sets Retry-After when the error
// carries a known wait, and writes the response.
func Write(c *fiber.Ctx, err error) error {
	e := FromError(err)
	if e.RetryAfterSeconds > 0 {
		c.Set(fiber.HeaderRetryAfter, strconv.Itoa(e.RetryAfterSeconds))
	}
	return c.Status(e.Status).JSON(e)
}
