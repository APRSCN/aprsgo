package utils

import "runtime"

// PrettierArchName provides a prettier name for the CPU architecture this
// binary was built for. Unknown architectures fall back to the raw GOARCH
// value.
func PrettierArchName() string {
	return prettierArchName(runtime.GOARCH)
}

// DefaultProcessorName provides a generic processor name derived from the build
// architecture (e.g. "Loong64 Processor"). It is used when the real CPU model
// can neither be detected nor read from the configuration, so the status page
// always shows something meaningful instead of an empty field.
func DefaultProcessorName() string {
	return PrettierArchName() + " Processor"
}

// prettierArchName maps a GOARCH value to its display name. It is split out
// from PrettierArchName so every architecture stays testable from any build
// host.
func prettierArchName(goarch string) string {
	switch goarch {
	case "386":
		return "x86"
	case "amd64":
		return "AMD64"
	case "arm":
		return "ARM"
	case "arm64":
		return "ARM64"
	case "loong64":
		return "Loong64"
	case "mips":
		return "MIPS"
	case "mipsle":
		return "MIPS LE"
	case "mips64":
		return "MIPS64"
	case "mips64le":
		return "MIPS64 LE"
	case "ppc64":
		return "PowerPC64"
	case "ppc64le":
		return "PowerPC64 LE"
	case "riscv64":
		return "RISC-V 64"
	case "s390x":
		return "S390x"
	case "wasm":
		return "WebAssembly"
	default:
		return goarch
	}
}
