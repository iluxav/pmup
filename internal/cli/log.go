package cli

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/iluxav/pmup/internal/spec"
	"github.com/iluxav/pmup/internal/state"
)

func cmdLog(args []string) error {
	fs := flag.NewFlagSet("log", flag.ContinueOnError)
	follow := fs.Bool("f", false, "follow")
	lines := fs.Int("n", 50, "lines of history per instance")
	target, err := parseNameAndFlags(fs, args)
	if err != nil {
		return err
	}
	if target == "" {
		return fmt.Errorf("usage: pmup log <name>[.instance] [-f] [-n N]")
	}

	// "api" = all instances merged; "api.2" = just instance 2.
	name, only := target, -1
	if base, idx, ok := strings.Cut(target, "."); ok {
		i, err := strconv.Atoi(idx)
		if err != nil {
			return fmt.Errorf("bad instance in %q — use e.g. %s.0", target, base)
		}
		name, only = base, i
	}
	sp, err := spec.Load(name)
	if err != nil {
		return err
	}
	if only >= max(sp.Scale, 1) {
		if _, serr := os.Stat(state.LogPath(name, only)); serr != nil {
			return fmt.Errorf("%s has no instance %d (scale is %d)", name, only, sp.Scale)
		}
	}

	var files []logFile
	for i := 0; i < max(sp.Scale, 1); i++ {
		if only >= 0 && i != only {
			continue
		}
		files = append(files, logFile{path: state.LogPath(name, i), prefix: fmt.Sprintf("[%d] ", i)})
	}
	if only < 0 && len(files) == 1 {
		files[0].prefix = "" // single instance: no noise
	}

	for i := range files {
		files[i].dumpTail(*lines)
	}
	if !*follow {
		return nil
	}
	// Merged view is a read-time concern (AGENTS.md): poll each file and
	// print new lines with the instance prefix as they arrive.
	for {
		time.Sleep(200 * time.Millisecond)
		for i := range files {
			files[i].dumpNew()
		}
	}
}

type logFile struct {
	path   string
	prefix string
	offset int64
	buf    []byte // partial trailing line
}

// dumpTail prints the last n lines and records the end offset.
func (f *logFile) dumpTail(n int) {
	b, err := os.ReadFile(f.path)
	if err != nil {
		return
	}
	f.offset = int64(len(b))
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	for _, l := range lines {
		fmt.Println(f.prefix + l)
	}
}

// dumpNew prints whole lines appended since the last call.
func (f *logFile) dumpNew() {
	fh, err := os.Open(f.path)
	if err != nil {
		return
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil || st.Size() == f.offset {
		return
	}
	if st.Size() < f.offset {
		f.offset = 0 // truncated (10MB cap): start over
	}
	if _, err := fh.Seek(f.offset, 0); err != nil {
		return
	}
	b := make([]byte, st.Size()-f.offset)
	n, _ := fh.Read(b)
	f.offset += int64(n)
	f.buf = append(f.buf, b[:n]...)
	for {
		i := strings.IndexByte(string(f.buf), '\n')
		if i < 0 {
			return
		}
		fmt.Println(f.prefix + string(f.buf[:i]))
		f.buf = f.buf[i+1:]
	}
}
