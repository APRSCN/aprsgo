package api

import (
	"net/http"

	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/requestid"
	"go.uber.org/zap"
)

type response[T any] struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data T      `json:"data"`
}

// Resp wraps data in the API envelope; HTTP errors also set its code.
func Resp[T any](c fiber.Ctx, httpCode int, statusCode int, data T, msg string) error {
	if httpCode != http.StatusOK {
		statusCode = httpCode
	}
	return c.Status(httpCode).JSON(response[T]{statusCode, msg, data})
}

// RespSuccess encodes data in a successful JSON response.
func RespSuccess[T any](c fiber.Ctx, data T) error {
	return Resp(c, http.StatusOK, http.StatusOK, data, "success")
}

// RespNotFound sends the standard JSON response for an unknown route.
func RespNotFound(c fiber.Ctx) error {
	return Resp(c, http.StatusNotFound, 0, any(nil), "not found")
}

// RespInternalServerError logs the cause with the request ID and returns a
// generic response.
func RespInternalServerError(c fiber.Ctx, err error) error {
	requestID := requestid.FromContext(c)
	logger.L.Error(
		"internal server error happened",
		zap.Error(err),
		zap.String("request_id", requestID),
	)
	return Resp(c, http.StatusInternalServerError, 0, any(nil), "internal server error")
}
