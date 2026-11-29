package claude

import (
	"context"
	"errors"
	"time"
)

func endProcess(context.Context, int, time.Time) error {
	return errors.New("claude: taking a session over is not supported here")
}
