// Package version содержит метаданные сборки OCPool.
// Значения переопределяются через -ldflags при сборке:
//
//	-X ocpool/internal/version.Version=v1.0.0
//	-X ocpool/internal/version.Commit=<sha>
//	-X ocpool/internal/version.BuildDate=<RFC3339>
package version

import "fmt"

var (
	// Version — семантическая версия релиза (v1.0.0, v1.0.1, ...).
	Version = "v1.0.0-dev"
	// Commit — полный SHA коммита, из которого собран бинарник.
	Commit = "none"
	// BuildDate — дата сборки в формате RFC3339.
	BuildDate = "unknown"
)

// String возвращает человекочитаемую строку версии.
func String() string {
	return fmt.Sprintf("OCPool %s (commit %s, built %s)", Version, Commit, BuildDate)
}

// Short возвращает только номер версии.
func Short() string { return Version }
