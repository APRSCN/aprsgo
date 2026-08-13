package utils

import (
	"runtime"
	"strings"
	"testing"
)

func TestPrettierArchName(t *testing.T) {
	tests := []struct {
		goarch string
		want   string
	}{
		{"386", "x86"},
		{"amd64", "AMD64"},
		{"arm", "ARM"},
		{"arm64", "ARM64"},
		{"loong64", "Loong64"},
		{"mips", "MIPS"},
		{"mipsle", "MIPS LE"},
		{"mips64", "MIPS64"},
		{"mips64le", "MIPS64 LE"},
		{"ppc64", "PowerPC64"},
		{"ppc64le", "PowerPC64 LE"},
		{"riscv64", "RISC-V 64"},
		{"s390x", "S390x"},
		{"wasm", "WebAssembly"},
		// Unknown architectures keep the raw GOARCH value.
		{"sparc64", "sparc64"},
		{"", ""},
	}
	for _, tt := range tests {
		t.Run(tt.goarch, func(t *testing.T) {
			if got := prettierArchName(tt.goarch); got != tt.want {
				t.Fatalf("prettierArchName(%q) = %q, want %q", tt.goarch, got, tt.want)
			}
		})
	}
}

func TestDefaultProcessorName(t *testing.T) {
	got := DefaultProcessorName()
	if !strings.HasSuffix(got, " Processor") {
		t.Fatalf("DefaultProcessorName() = %q, want a name ending in \" Processor\"", got)
	}
	if got != prettierArchName(runtime.GOARCH)+" Processor" {
		t.Fatalf("DefaultProcessorName() = %q, want it built from GOARCH %q", got, runtime.GOARCH)
	}
}
