// Command measure compares the three stages on this computer, see load/README.md.
//
//	measure plan     what will run and how long it takes
//	measure prepare  build the stages and make their data. `run` does it too when it is needed
//	measure run      all runs that have no result yet. It can be stopped and started again
//	measure report   turn the results into docs/COMPARISON.md
//	measure clean    remove the containers and the data of the measurements, but no results
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"time"
)

const officialResults = "load/results"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "measure:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("measure", flag.ContinueOnError)
	path := flags.String("protocol", "load/protocol.json", "what to measure")
	results := flags.String("results", officialResults, "folder for the results")
	only := flags.String("only", "", "only runs whose name begins with this, such as L4-stage3")
	if len(args) == 0 {
		return errors.New("plan, prepare, run, report or clean?")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	protocol, err := loadProtocol(*path)
	if err != nil {
		return err
	}
	if protocol.Dry && filepath.Clean(*results) == officialResults {
		return errors.New("the numbers of a dry run are no results, so they need another folder, see -results")
	}
	runs := open(protocol.Runs(), func(r Run) bool { return !strings.HasPrefix(r.Name(), *only) })
	switch args[0] {
	case "plan":
		protocol.Print(runs)
		return nil
	case "prepare":
		_, err := prepare(ctx)
		return err
	case "run":
		return runAll(ctx, protocol, runs, *results)
	case "report":
		return writeReport(protocol, *results, "docs/COMPARISON.md")
	case "clean":
		return clean(ctx)
	}
	return fmt.Errorf("unknown command %q", args[0])
}

func runAll(ctx context.Context, p Protocol, runs []Run, folder string) error {
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	code, err := prepare(ctx)
	if err != nil {
		return err
	}
	path := func(r Run) string { return filepath.Join(folder, r.Name()+".json") }
	left := open(runs, func(r Run) bool {
		found, err := load(path(r))
		return err == nil && len(found.Problems) == 0 && found.Code == code[r.Stage] && reflect.DeepEqual(found.Settings, r.Test)
	})
	fmt.Printf("%d of %d runs have a result\n", len(runs)-len(left), len(runs))
	p.Print(left)
	failed := 0
	for i, r := range left {
		fmt.Printf("%s  %d of %d  %s\n", time.Now().Format("15:04:05"), i+1, len(left), r.Name())
		result := measure(ctx, p, r, code[r.Stage])
		if ctx.Err() != nil {
			return errors.New("stopped. The same command goes on with this run")
		}
		if before, err := load(path(r)); err == nil && len(before.Problems) > 0 {
			result.Earlier = append(before.Earlier, before.Problems)
		}
		if err := save(path(r), result); err != nil {
			return err
		}
		for _, problem := range result.Problems {
			fmt.Println("  problem:", problem)
		}
		failed += min(len(result.Problems), 1)
	}
	if failed > 0 {
		return fmt.Errorf("%d runs had problems. The same command tries them again", failed)
	}
	return nil
}

func clean(ctx context.Context) error {
	var errs []error
	for stage := 1; stage <= 3; stage++ {
		shop, err := newShop(stage)
		if err != nil {
			return err
		}
		errs = append(errs, shop.remove(ctx))
	}
	volumes, err := docker(ctx, "volume", "ls", "--quiet", "--filter", "name=^everything-ms-seed-")
	errs = append(errs, err)
	for _, volume := range strings.Fields(volumes) {
		_, err := docker(ctx, "volume", "rm", volume)
		errs = append(errs, err)
	}
	if err := os.Remove(filepath.Join(folder, "seeds.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
