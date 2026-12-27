//go:build curtaintrial && relaytrial

package curtain

import (
	"context"
	"errors"
	"time"
)

// RunPreview uses the same checks and cleanup without authorizing any session.
// The preview closes after at most three seconds, even on interruption.
func RunPreview(ctx context.Context, ready func(int), interrupt func(string)) error {
	if ctx == nil || ready == nil || interrupt == nil {
		return errors.New("缺少遮挡自检参数")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return display(ctx, "", true, ready, interrupt)
}
