package logger

import (
	"io"
	"os"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/goccy/go-json"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinch/lumberjack.v2"
)

// L is installed once before starting workers and remains valid through shutdown.
var L *zap.Logger
var logLevel = zap.NewAtomicLevel()
var logFile *lumberjack.Logger
var systemLog io.Closer

// Init validates file output and installs the process logger.
func Init() error {
	Reload()

	// Create config
	encoderConfig := zapcore.EncoderConfig{
		TimeKey:        "time",
		LevelKey:       "level",
		NameKey:        "logger",
		CallerKey:      "caller",
		FunctionKey:    zapcore.OmitKey,
		MessageKey:     "msg",
		StacktraceKey:  "stacktrace",
		LineEnding:     zapcore.DefaultLineEnding,
		EncodeLevel:    zapcore.CapitalLevelEncoder,
		EncodeTime:     zapcore.ISO8601TimeEncoder,
		EncodeDuration: zapcore.SecondsDurationEncoder,
		EncodeCaller:   zapcore.ShortCallerEncoder,
		NewReflectedEncoder: func(w io.Writer) zapcore.ReflectedEncoder {
			enc := json.NewEncoder(w)
			enc.SetEscapeHTML(false)
			return enc
		},
	}

	cores := make([]zapcore.Core, 0)

	settings := config.Get().Log
	out := os.Stdout
	if settings.Output == "stderr" {
		out = os.Stderr
	}
	stdoutCore := zapcore.NewCore(
		zapcore.NewConsoleEncoder(encoderConfig),
		zapcore.Lock(out),
		logLevel,
	)
	switch settings.Output {
	case "syslog":
		out, err := openSyslog(settings.Name)
		if err != nil {
			return err
		}
		systemLog = out
		cores = append(cores, priorityCore(encoderConfig, out, logLevel))
	case "file":
	default:
		cores = append(cores, stdoutCore)
	}

	// Output to log file
	if settings.File != "" {
		fileWriter := &lumberjack.Logger{
			Filename:   settings.File,
			MaxSize:    settings.MaxSize,
			MaxBackups: settings.MaxBackups,
			MaxAge:     settings.MaxAge,
			Compress:   settings.Compress,
			LocalTime:  true,
		}

		if _, err := fileWriter.Write(nil); err != nil {
			return err
		}
		logFile = fileWriter
		fileCore := zapcore.NewCore(
			zapcore.NewJSONEncoder(encoderConfig),
			zapcore.AddSync(fileWriter),
			logLevel,
		)
		cores = append(cores, fileCore)
	}

	// Create zap core
	core := zapcore.NewTee(cores...)

	// Create zap logger
	L = zap.New(core, zap.AddCaller(), zap.AddStacktrace(zap.DPanicLevel))

	L.Debug("logger initialised")
	return nil
}

// Reload applies the debug flag without replacing the logger used by workers.
func Reload() {
	level := zap.InfoLevel
	switch config.Get().Log.Level {
	case "debug":
		level = zap.DebugLevel
	case "warn", "warning":
		level = zap.WarnLevel
	case "error", "err", "crit", "critical", "alert", "emerg":
		level = zap.ErrorLevel
	case "":
		if config.Debug() {
			level = zap.DebugLevel
		}
	}
	logLevel.SetLevel(level)
}

// Cleanup flushes all sinks and closes the log file after workers stop.
func Cleanup() {
	if L != nil {
		_ = L.Sync()
	}
	if logFile != nil {
		_ = logFile.Close()
		logFile = nil
	}
	if systemLog != nil {
		_ = systemLog.Close()
		systemLog = nil
	}
}
