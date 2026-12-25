//go:build !cgo || (!darwin && !windows)

package easytier

import "context"

func loadNative(string) bool { return false }
func (*Engine) Start(context.Context, bool, string, string, Exchange) (Pair, error) {
	return nil, ErrUnavailable
}
