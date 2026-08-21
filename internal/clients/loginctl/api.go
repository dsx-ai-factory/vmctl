package loginctl

import "context"

type Client interface {
	LingerEnabled(context.Context, string) (bool, error)
}
