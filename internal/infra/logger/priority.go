package logger

import (
	"io"
	"strings"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

type systemWriter interface {
	io.Closer
	Debug(string) error
	Info(string) error
	Warning(string) error
	Err(string) error
	Crit(string) error
}

type priorityWriter func(string) error

// Write submits one encoded entry without its final newline. On a sink
// error it reports zero bytes written and returns the underlying error.
func (w priorityWriter) Write(p []byte) (int, error) {
	if err := w(strings.TrimSuffix(string(p), "\n")); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Use the native priority for each entry. A single syslog.Writer.Write
// would assign LOG_INFO even to failed upgrades and connection errors
func priorityCore(encoder zapcore.EncoderConfig, out systemWriter, level zapcore.LevelEnabler) zapcore.Core {
	var cores []zapcore.Core
	for _, target := range []struct {
		level zapcore.Level
		write priorityWriter
	}{
		{zap.DebugLevel, out.Debug},
		{zap.InfoLevel, out.Info},
		{zap.WarnLevel, out.Warning},
		{zap.ErrorLevel, out.Err},
		{zap.DPanicLevel, out.Crit},
	} {
		enabled := zap.LevelEnablerFunc(func(l zapcore.Level) bool {
			return level.Enabled(l) && min(l, zap.DPanicLevel) == target.level
		})
		cores = append(cores, zapcore.NewCore(zapcore.NewJSONEncoder(encoder), zapcore.AddSync(target.write), enabled))
	}
	return zapcore.NewTee(cores...)
}
