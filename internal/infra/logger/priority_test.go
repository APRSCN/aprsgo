package logger

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"go.uber.org/zap"
)

type testSink struct {
	priorities []string
	data       []string
}

func (s *testSink) add(level, text string) error {
	s.priorities = append(s.priorities, level)
	s.data = append(s.data, text)
	return nil
}

func (s *testSink) Debug(v string) error   { return s.add("debug", v) }
func (s *testSink) Info(v string) error    { return s.add("info", v) }
func (s *testSink) Warning(v string) error { return s.add("warning", v) }
func (s *testSink) Err(v string) error     { return s.add("error", v) }
func (s *testSink) Crit(v string) error    { return s.add("critical", v) }
func (s *testSink) Close() error           { return nil }

func TestSystemLogPriorities(t *testing.T) {
	var sink testSink
	level := zap.NewAtomicLevelAt(zap.InfoLevel)
	log := zap.New(priorityCore(zap.NewProductionEncoderConfig(), &sink, level))
	log.Debug("hidden")
	log.Info("ready")
	log.Warn("backoff")
	log.Error("reload")
	log.DPanic("critical")
	level.SetLevel(zap.DebugLevel)
	log.Debug("visible")
	if !slices.Equal(sink.priorities, []string{"info", "warning", "error", "critical", "debug"}) {
		t.Fatal(sink.priorities)
	}
	for _, v := range sink.data {
		if !json.Valid([]byte(v)) || v[len(v)-1] == '\n' {
			t.Fatalf("unexpected system log encoding: %q", v)
		}
	}
	broken := errors.New("system log offline")
	writer := priorityWriter(func(string) error { return broken })
	if n, err := writer.Write([]byte("x")); n != 0 || !errors.Is(err, broken) {
		t.Fatalf("lost output failure: %d %v", n, err)
	}
}
