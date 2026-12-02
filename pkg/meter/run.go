package meter

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

// Run executes argv, capturing its wall time and exit code. Output is passed
// straight through to the caller's stdout and stderr so a metered command
// behaves like the command itself.
//
// Stdout and Stderr are set to the real *os.File streams rather than pipes:
// with a pipe, exec waits for the copy goroutine to drain, which blocks until
// any grandchild process exits and would defeat the timeout. WaitDelay is set
// as a second guard for the same reason.
func Run(ctx context.Context, argv []string, timeout time.Duration) (Result, error) {
	if len(argv) == 0 {
		return Result{}, errors.New("meter: no command given")
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = 2 * time.Second

	start := time.Now()
	err := cmd.Run()
	elapsed := time.Since(start)

	res := Result{Duration: elapsed}
	if ctx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		res.ExitCode = 124 // the conventional timeout exit code
		return res, nil
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			return res, nil
		}
		return res, err
	}
	return res, nil
}
