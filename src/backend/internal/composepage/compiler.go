package composepage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"nelvi/internal/nexarelease"
	"nelvi/internal/store"
)

const (
	compileTimeout  = time.Minute
	maxProgramBytes = 512 * 1024
)

// SandboxCommand is the subcommand of the Core binary that starts the compiler
// without network access.
const SandboxCommand = "compose-compile"

// script formats and compiles every page. The limits apply to each compiler
// process: 10 s CPU time, 8 MB file size and, on Linux, 1 GB address space.
const script = `set -e
ulimit -c 0
ulimit -t 10
ulimit -f 16384
%s
nexac=$1; shift
for page in "$@"; do
  echo "page $page"
  "$nexac" fmt "$page.nxsh"
  "$nexac" compile --out "$page.nxb" "$page.nxsh" page.nxsh
done
`

// Compiler compiles pages with the nexac that is installed next to the Core.
type Compiler struct {
	once    sync.Once
	path    string
	version string
	err     error
}

// Version identifies compiler, page tags and generator. A program compiled with
// another version is compiled again.
func (c *Compiler) Version() (string, error) {
	c.once.Do(func() {
		if c.path, c.err = nexarelease.Compiler(); c.err != nil {
			return
		}
		var binary []byte
		if binary, c.err = os.ReadFile(c.path); c.err != nil {
			return
		}
		sum := sha256.New()
		sum.Write(binary)
		sum.Write([]byte(declarations))
		sum.Write([]byte(sourceRevision))
		c.version = "nexa-" + hex.EncodeToString(sum.Sum(nil))[:16]
	})
	return c.version, c.err
}

var failedPage = regexp.MustCompile(`(?m)^page (\d+)$`)

// Compile returns the program of every page, in order.
func (c *Compiler) Compile(ctx context.Context, pages []store.ComposePublishedPage, templates store.ComposeTemplates) ([][]byte, error) {
	if len(pages) == 0 {
		return nil, nil
	}
	if _, err := c.Version(); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "nelvi-compose-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "page.nxsh"), []byte(declarations), 0o600); err != nil {
		return nil, err
	}
	memory := ""
	if hasMemoryLimit {
		memory = "ulimit -v 1048576"
	}
	arguments := []string{SandboxCommand, "/bin/sh", "-c", fmt.Sprintf(script, memory), "nelvi-compose", c.path}
	for i, page := range pages {
		source, err := Source(page, templates)
		if err != nil {
			return nil, fmt.Errorf("page %s: %w", page.Path, err)
		}
		name := strconv.Itoa(i)
		if err := os.WriteFile(filepath.Join(dir, name+".nxsh"), []byte(source), 0o600); err != nil {
			return nil, err
		}
		arguments = append(arguments, name)
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, compileTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, self, arguments...)
	command.Dir = dir
	command.Env = []string{} // The compiler needs nothing of the Core's environment.
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }
	command.WaitDelay = 5 * time.Second
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	if err := command.Run(); err != nil {
		where := "compiler"
		if found := failedPage.FindAllStringSubmatch(output.String(), -1); len(found) > 0 {
			if index, convErr := strconv.Atoi(found[len(found)-1][1]); convErr == nil && index < len(pages) {
				where = "page " + pages[index].Path
			}
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s: %w", where, ctx.Err())
		}
		return nil, fmt.Errorf("%s: %w: %s", where, err, strings.TrimSpace(failedPage.ReplaceAllString(output.String(), "")))
	}
	programs := make([][]byte, len(pages))
	for i, page := range pages {
		program, err := os.ReadFile(filepath.Join(dir, strconv.Itoa(i)+".nxb"))
		if err != nil {
			return nil, err
		}
		if len(program) == 0 || len(program) > maxProgramBytes {
			return nil, fmt.Errorf("page %s: %w", page.Path, errProgramSize)
		}
		programs[i] = program
	}
	return programs, nil
}

var errProgramSize = errors.New("the compiled page is too large")
