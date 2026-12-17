package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// cliResult is a bounded command outcome.
type cliResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
	Duration time.Duration
}

func (r cliResult) Combined() string {
	if r.Stdout != "" && r.Stderr != "" {
		return r.Stdout + "\n" + r.Stderr
	}
	if r.Stdout != "" {
		return r.Stdout
	}
	return r.Stderr
}

func (r cliResult) OK() bool { return r.ExitCode == 0 }

// cliRunner executes the aliyunpan binary. It is an interface so tests inject a
// fake binary/runner without touching the network.
type cliRunner interface {
	// Run executes args with the given config dir and environment. stdin is
	// optional; most commands run without interaction.
	Run(ctx context.Context, bin string, configDir string, args []string, timeout time.Duration, stdin string) cliResult
	// Look resolves the binary path.
	Look(configured string) (string, error)
}

type execRunner struct{}

func (execRunner) Look(configured string) (string, error) {
	if strings.TrimSpace(configured) != "" {
		configured = strings.TrimSpace(configured)
		if p, err := exec.LookPath(configured); err == nil {
			return p, nil
		}
		// LookPath resolves bare names against PATH; for an explicit path that
		// exists but is not executable, report the real error to doctor.
		if fi, err := os.Stat(configured); err == nil {
			if fi.IsDir() || fi.Mode()&0o111 == 0 {
				return "", fmt.Errorf("aliyunpan path is not an executable file: %s", configured)
			}
			return configured, nil
		}
		return "", fmt.Errorf("aliyunpan not found at configured path: %s", configured)
	}
	return exec.LookPath("aliyunpan")
}

func (execRunner) Run(ctx context.Context, bin string, configDir string, args []string, timeout time.Duration, stdin string) cliResult {
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, args...)
	// Keep the CLI's config/token store inside the extension data dir.
	cmd.Env = append(os.Environ(),
		"ALIYUNPAN_CONFIG_DIR="+configDir,
		// Enables the hidden `sharew list` command in v0.4.x release builds.
		"ALIYUNPAN_NONE_OPENAPI=1",
		// Avoid interactive update prompts / color noise.
		"NO_COLOR=1",
	)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	start := time.Now()
	runErr := cmd.Run()
	dur := time.Since(start)
	res := cliResult{Stdout: stdout.String(), Stderr: stderr.String(), Duration: dur}
	if runErr == nil {
		res.ExitCode = 0
		return res
	}
	if exitErr, ok := runErr.(*exec.ExitError); ok {
		res.ExitCode = exitErr.ExitCode()
		return res
	}
	// Binary missing / failed to start.
	res.ExitCode = -1
	res.Stderr = runErr.Error()
	return res
}
