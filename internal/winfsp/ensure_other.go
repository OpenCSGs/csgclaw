//go:build !windows

package winfsp

import "context"

func Ensure(context.Context) error { return nil }
