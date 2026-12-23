package handler

import (
	"io/fs"
	"time"

	"github.com/APRSCN/aprsgo/internal/handler/api"
	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/middleware"
	"github.com/go-playground/validator/v10"
	fiberzap "github.com/gofiber/contrib/v3/zap"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/compress"
	recoverer "github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/gofiber/fiber/v3/middleware/requestid"
	"github.com/gofiber/fiber/v3/middleware/static"
	"github.com/gofiber/utils/v2"
	"go.gh.ink/json"
)

type structValidator struct {
	validate *validator.Validate
}

// Validate applies the configured struct rules and returns all field errors.
func (v *structValidator) Validate(out any) error {
	return v.validate.Struct(out)
}

// fiberAPP builds the GoFiber application. webFS is the embedded Nuxt SSG
// bundle; it may be nil in tests, in which case no static UI is served.
func fiberAPP(webFS fs.FS) *fiber.App {
	return application(webFS, combinedPort, &httpLimit{})
}

func application(webFS fs.FS, role httpRole, limit *httpLimit) *fiber.App {
	return applicationForRole(webFS, func() httpRole { return role }, limit)
}

// Query the role on each request, including requests on an HTTP connection
// established before a configuration reload
func applicationForRole(webFS fs.FS, role func() httpRole, limit *httpLimit) *fiber.App {
	app := fiber.New(fiber.Config{
		JSONEncoder: json.Marshal,
		JSONDecoder: json.Unmarshal,
		ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second,
		BodyLimit:       2 * maxSubmitBody,
		StructValidator: &structValidator{validate: validator.New()},
		ErrorHandler:    api.RespInternalServerError,
	})

	// Use recoverer
	app.Use(recoverer.New())

	// Use requestID middleware
	app.Use(requestid.New(requestid.Config{
		Next:      nil,
		Header:    fiber.HeaderXRequestID,
		Generator: utils.UUIDv4,
	}))

	// Use global logger
	app.Use(fiberzap.New(fiberzap.Config{
		Logger:   logger.L,
		SkipURIs: []string{"/api/ping", "/api/status", "/api/stats", "/api/clients", "/healthz", "/readyz", "/status.json", "/counterdata"},
		Fields:   []string{"ip", "latency", "status", "method", "path", "requestId"},
	}))

	// Use customer header middleware
	app.Use(middleware.CustomHeader)

	registerSubmit(app, role)
	app.Use(func(c fiber.Ctx) error {
		if role()&statusPort == 0 {
			return api.RespNotFound(c)
		}
		return c.Next()
	})
	// Large monitoring documents grow with the number of connected stations
	app.Use(compress.New(compress.Config{Level: compress.LevelBestSpeed, Next: func(c fiber.Ctx) bool {
		switch c.Path() {
		case "/status.json", "/counterdata", "/api/status", "/api/clients", "/api/stats":
			return c.Method() != fiber.MethodGet
		}
		return true
	}}))
	registerAPI(app)
	registerMonitoring(app, limit, webFS)
	registerStatic(app, webFS)

	// Not found router handler
	app.Use(func(c fiber.Ctx) error {
		return api.RespNotFound(c)
	})

	return app
}

// registerAPI wires the JSON API under /api.
func registerAPI(app *fiber.App) {
	apiRoutes := app.Group("/api")

	apiRoutes.All("/ping", func(c fiber.Ctx) error {
		return api.RespSuccess(c, struct {
			Msg   string  `json:"msg"`
			Stamp float64 `json:"stamp"`
		}{
			Msg:   "pong",
			Stamp: float64(time.Now().UnixNano()) / 1e9,
		})
	})
	apiRoutes.Get("/status", Status)
	apiRoutes.Get("/clients", Clients)
	apiRoutes.Get("/stats", Stats)
}

// registerSubmit wires the HTTP packet submit endpoints.
// Clients historically POST to "/"; we also expose "/api/submit".
func registerSubmit(app *fiber.App, role func() httpRole) {
	upload := func(c fiber.Ctx) error {
		if role()&uploadPort == 0 {
			return api.RespNotFound(c)
		}
		return Submit(c)
	}
	app.Post("/", upload)
	app.Post("/api/submit", upload)
}

// registerStatic serves the embedded Nuxt SSG bundle. The SPA fallback returns
// index.html for unknown GET routes so client-side routing works.
func registerStatic(app *fiber.App, webFS fs.FS) {
	if webFS == nil {
		return
	}
	app.Use("/", static.New("", static.Config{
		FS:         webFS,
		Browse:     false,
		IndexNames: []string{"index.html"},
	}))
}
