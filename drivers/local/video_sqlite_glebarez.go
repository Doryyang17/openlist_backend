//go:build !sqlite_cgo_compat && !(linux && (mips || mips64 || mips64le || mipsle || loong64)) && !(windows && 386)

package local

import _ "github.com/glebarez/go-sqlite"

const thumbSQLDriver = "sqlite"
