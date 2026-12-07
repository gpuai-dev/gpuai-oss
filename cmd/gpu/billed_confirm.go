package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/gpuai-dev/gpuai-oss/internal/apiclient"
)

// errBilledNotConfirmed is returned when a billed launch was not approved.
var errBilledNotConfirmed = errors.New("launch cancelled: nothing was created and nothing is billed")

// isInteractive reports whether in is a terminal a person can answer on. A
// var so tests can drive the prompt.
var isInteractive = func(in io.Reader) bool {
	f, ok := in.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// billedLaunch describes the launch being checked.
type billedLaunch struct {
	gpuType    string
	gpuCount   int
	region     string
	tier       string
	offeringID string
	// cap is the price cap the request carries, nil when uncapped.
	cap *float64
}

// billedCandidates returns the catalog rows this launch could be placed on
// that are billed, and whether free rows match too. A pinned launch is
// billed when its pinned row is. A pin that is not in the listing is treated
// as billed if any matching row is, because the CLI cannot tell.
func billedCandidates(rows []apiclient.PricingRow, l billedLaunch) (billed []apiclient.PricingRow, freeAlso bool) {
	var matching []apiclient.PricingRow
	for _, r := range rows {
		if r.GPUCount < l.gpuCount || r.Available <= 0 {
			continue
		}
		matching = append(matching, r)
	}
	if l.offeringID != "" {
		for _, r := range matching {
			if r.OfferingID == l.offeringID {
				if r.Billed {
					return []apiclient.PricingRow{r}, false
				}
				return nil, true
			}
		}
		for _, r := range matching {
			if r.Billed {
				billed = append(billed, r)
			}
		}
		return billed, false
	}
	for _, r := range matching {
		if l.cap != nil && r.PricePerHour > *l.cap+1e-9 {
			continue // the server never places above the cap
		}
		if r.Billed {
			billed = append(billed, r)
		} else {
			freeAlso = true
		}
	}
	return billed, freeAlso
}

// confirmBilledLaunch stops a launch that can land on billed capacity until
// the user has seen the hourly price and agreed, either at the prompt or
// with --yes. Launches that can only land on free capacity (the mock
// supplier) pass straight through with no extra output.
//
// If the catalog cannot be read the launch is not blocked: the same server
// is about to be asked to create the instance, and an old server that does
// not report `billed` must keep working. A note is printed instead.
func confirmBilledLaunch(ctx context.Context, cmd *cobra.Command, client *apiclient.Client, l billedLaunch, yes bool) error {
	errOut := cmd.ErrOrStderr()
	rows, err := client.ListPricing(ctx, apiclient.ListPricingOpts{GPUType: l.gpuType, Region: l.region, Tier: l.tier})
	if err != nil {
		if !yes {
			fmt.Fprintln(errOut, "Note: could not read the catalog to check whether this launch is billed.")
		}
		return nil
	}
	billed, freeAlso := billedCandidates(rows, l)
	if len(billed) == 0 {
		return nil
	}
	low, high := billed[0].PricePerHour, billed[0].PricePerHour
	for _, r := range billed[1:] {
		low, high = min(low, r.PricePerHour), max(high, r.PricePerHour)
	}
	price := fmtUSD(low) + "/hr"
	if high > low {
		price = fmtUSD(low) + " to " + fmtUSD(high) + "/hr"
	}
	fmt.Fprintf(errOut, "\nThis launch rents a real GPU and is billed.\n"+
		"  %s x%d at %s for the whole instance, charged to the account connected to this server\n"+
		"  from the moment it is running until you terminate it (gpu instances terminate <id>).\n",
		l.gpuType, l.gpuCount, price)
	if freeAlso {
		fmt.Fprintln(errOut, "  Free capacity also matches. The cheapest capable capacity is used; pin a row with --offering-id to choose.")
	}
	if yes {
		fmt.Fprintln(errOut, "Confirmed with --yes.")
		return nil
	}
	in := cmd.InOrStdin()
	if !isInteractive(in) {
		return errors.New("this launch is billed and needs confirmation: re-run with --yes to accept the price shown above")
	}
	fmt.Fprint(errOut, "Launch and start billing? [y/N]: ")
	line, _ := bufio.NewReader(in).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return nil
	}
	return errBilledNotConfirmed
}
