package store

import "github.com/justmike1/arbetern/internal/logs"

var (
	logger      = logs.For("store")
	leaseLogger = logs.For("lease")
)
