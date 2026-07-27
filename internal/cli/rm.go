package cli

import (
	"fmt"
	"os"

	"github.com/iluxav/pmup/internal/spec"
	"github.com/iluxav/pmup/internal/state"
)

func cmdRm(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: pmup rm <name>")
	}
	name := args[0]
	sp, err := spec.Load(name)
	if err != nil {
		return err
	}
	if err := stopApp(name); err != nil {
		return err
	}
	if err := spec.Delete(name); err != nil {
		return err
	}
	for i := 0; i < max(sp.Scale, 1)+16; i++ { // sweep past old scales too
		os.Remove(sp.LogPath(i))
		os.Remove(state.LogPath(name, i)) // default location too, in case --log changed
		os.Remove(state.InstanceLockPath(name, i))
	}
	os.Remove(state.RouterLogPath(name))
	fmt.Printf("removed %s\n", name)
	return nil
}
