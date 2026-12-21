// Package archtest holds the architecture test only: it checks that
// internal/core (and pkg/apperrors, which the core imports) import nothing but
// the standard library and each other, that their types carry no struct
// tags, and that go.mod has no require directive.
//
// The test lives outside internal/core on purpose: it must read go.mod and
// walk the source tree, which needs os and path/filepath, two imports the
// core itself may not have.
package archtest
