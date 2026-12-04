package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/sonnes/gopi/pkg/catalog"
	"github.com/sonnes/gopi/pkg/catalog/env"
)

// modelsCommand returns the "gopi models" command. It lists the spec of
// each model that --model takes: the registered models of each provider
// and driver that gopi finds, and the models that each of them lists.
func modelsCommand() *cli.Command {
	return &cli.Command{
		Name:      "models",
		Usage:     "list the model specs of the providers and the drivers that gopi finds. Each provider lists its models from its API, and each driver from its CLI",
		ArgsUsage: "[provider...]",
		Action: func(ctx context.Context, c *cli.Command) error {
			set := loadModels(ctx, c.Root().ErrWriter, os.Getenv)
			return printModels(
				ctx,
				c.Root().Writer,
				c.Root().ErrWriter,
				homeDetectors(set),
				env.DriverDetectors(set),
				c.Args().Slice(),
			)
		},
	}
}

// printModels writes the spec of each model of providers to out, one
// per line, sorted. A name in providers is a provider or a driver. With
// no providers, it writes the models of each provider that ds find and
// of each driver that dds find. A driver starts its CLI to list. The
// error of a list goes to errOut, and the other lists go on.
func printModels(
	ctx context.Context,
	out io.Writer,
	errOut io.Writer,
	ds []catalog.Detector,
	dds []catalog.DriverDetector,
	providers []string,
) error {
	cat := catalog.New()
	found := cat.Detect(ds...)
	drivers := cat.DetectDrivers(dds...)
	if len(found) == 0 && len(drivers) == 0 {
		return noProviderErr(ds, dds)
	}
	all := slices.Concat(found, drivers)
	for _, id := range providers {
		if err := providerErr(ds, dds, all, id); err != nil {
			return err
		}
	}

	var providerIDs, driverIDs []string
	for _, id := range providers {
		isDriver := slices.ContainsFunc(drivers, func(d catalog.Detection) bool {
			return d.Provider == id
		})
		if isDriver {
			driverIDs = append(driverIDs, id)
		} else {
			providerIDs = append(providerIDs, id)
		}
	}
	// An empty list of IDs asks each provider or each driver, so a list
	// runs only when providers is empty or names one of its kind.
	var results []catalog.FetchResult
	if len(providers) == 0 || len(providerIDs) > 0 {
		results = append(results, cat.FetchModels(ctx, providerIDs...)...)
	}
	if len(providers) == 0 || len(driverIDs) > 0 {
		results = append(results, cat.FetchDriverModels(ctx, driverIDs...)...)
	}
	for _, r := range results {
		if r.Err != nil {
			fmt.Fprintf(errOut, "gopi: %v\n", r.Err)
		}
	}
	specs := slices.Concat(cat.Specs(), cat.DriverSpecs())
	slices.Sort(specs)
	for _, spec := range specs {
		id, _, _ := strings.Cut(spec, "/")
		if len(providers) > 0 && !slices.Contains(providers, id) {
			continue
		}
		fmt.Fprintln(out, spec)
	}
	return nil
}

// providerErr returns an error if found does not have the provider or
// the driver id. The error names the credential of a provider that ds
// know, or the CLI of a driver that dds know, or lists the providers
// and the drivers.
func providerErr(
	ds []catalog.Detector,
	dds []catalog.DriverDetector,
	found []catalog.Detection,
	id string,
) error {
	isFound := slices.ContainsFunc(found, func(d catalog.Detection) bool {
		return d.Provider == id
	})
	if isFound {
		return nil
	}
	var own []catalog.Detector
	known := make(map[string]bool)
	for _, d := range ds {
		known[d.Provider] = true
		if d.Provider == id {
			own = append(own, d)
		}
	}
	if len(own) > 0 {
		return fmt.Errorf("provider %q has no credential: set %s", id, sources(own))
	}
	var ownDrivers []catalog.DriverDetector
	for _, d := range dds {
		known[d.Provider] = true
		if d.Provider == id {
			ownDrivers = append(ownDrivers, d)
		}
	}
	if len(ownDrivers) > 0 {
		return fmt.Errorf("driver %q is not found: install %s", id, driverSources(ownDrivers))
	}
	return fmt.Errorf("no provider %q: use one of %s", id, strings.Join(slices.Sorted(maps.Keys(known)), ", "))
}

// withHint adds to err the command that lists the models, if err is an
// unknown model of a known provider or an unknown bare model ID.
func withHint(err error) error {
	var unknown *catalog.UnknownModelError
	if !errors.As(err, &unknown) || len(unknown.Providers) > 0 {
		return err
	}
	command := "gopi models"
	if unknown.Provider != "" {
		command += " " + unknown.Provider
	}
	return fmt.Errorf("%w: list the models with %q", err, command)
}
