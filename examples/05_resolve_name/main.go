// Package main demonstrates astronomical name resolution.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"

	"github.com/TuSKan/astrogo/catalog"
	"github.com/TuSKan/astrogo/examples/internal/show"
)

func main() {
	// OpenNGC fetches its catalog data over the network, like every other
	// astrogo catalog provider: catalog.NewResolver's first use of
	// catalog.OpenNGC below fetches it (content-checked, so a re-run only costs
	// a HEAD probe once cached). No need to import catalog/openngc directly.
	// Earth orientation loads on first need, a download the first time.
	// Resolving a name involves no site and no instant, so nothing here reads
	// it.
	ctx := context.Background()

	resolver := catalog.NewResolver(catalog.OpenNGC, catalog.SIMBAD, catalog.MAST)

	query := "Andromeda"
	show.Title("Name resolution", fmt.Sprintf("Search(%q) across OpenNGC, SIMBAD and MAST", query))

	// 3. Perform a fuzzy Search combining all endpoints.
	//
	// The error is checked rather than discarded, and that distinction is the
	// point: an empty result now means the catalogs were asked and matched
	// nothing, where an error means at least one could not be reached. They
	// used to be the same answer.
	//
	// A catalog that cannot be reached does not cost the others' matches:
	// Search returns them with an error wrapping catalog.ErrIncomplete, which
	// names each catalog that failed and why. Only an error without it means
	// nothing usable came back.
	results, err := resolver.Search(ctx, query)

	incomplete := errors.Is(err, catalog.ErrIncomplete)
	if err != nil && !incomplete {
		log.Fatalf("search: %v", err)
	}

	if incomplete {
		fmt.Println()
		show.Note("Some catalogs could not answer, so these results may be missing their matches:", err.Error())
	}

	if len(results) == 0 {
		show.Note("", "No matches found.")
		return
	}

	// 4. The merged, ranked targets: one row each, however many catalogs
	// contributed to it, every one of them named, since a catalog whose match
	// was merged into another's row would otherwise not show at all.
	tab := show.NewTable(show.Right("#"), show.Left("Name"), show.Left("Kind"), show.Left("Catalogs"),
		show.Right("RA"), show.Right("Dec"))

	matched := map[string]bool{}

	for i, t := range results {
		ra, dec := "", ""
		if t.HasCoord {
			ra, dec = t.Coord.RA().HMSString(1), t.Coord.Dec().DMSString(0)
		}

		var from []string

		for _, s := range t.Sources {
			if !slices.Contains(from, s.Provider) {
				from = append(from, s.Provider)
			}

			matched[s.Provider] = true
		}

		tab.Row(strconv.Itoa(i+1), t.Name, string(t.Kind), strings.Join(from, ", "), ra, dec)
	}

	fmt.Println()
	tab.Print()

	// A catalog that answered with no match is an answer too, and says so;
	// one that could not answer is in the note above instead.
	if !incomplete {
		var none []string

		for _, name := range []string{"openngc", "simbad", "mast"} {
			if !matched[name] {
				none = append(none, name)
			}
		}

		if len(none) > 0 {
			show.Note("", fmt.Sprintf("Asked and matched nothing: %s.", strings.Join(none, ", ")))
		}
	}

	// Up to three aliases each, which is why a row matched.
	show.Section("Why they matched")

	for i, t := range results {
		if len(t.Aliases) == 0 {
			continue
		}

		alts := t.Aliases[:min(len(t.Aliases), 3)]
		show.Note(fmt.Sprintf("%d. %s", i+1, strings.Join(alts, ", ")))
	}

	// 5. Resolve cross-matches every provider's hit for one name and merges
	// them into a single, richer Target, recording which catalog gave each
	// field.
	exact, err := resolver.Resolve(ctx, "M31")
	if err != nil {
		log.Fatalf("resolve: %v", err)
	}

	show.Section(`Resolve("M31")`)
	show.Fields(
		show.KV("Name", "%s", exact.Name),
		show.KV("ID", "%s", exact.ID),
		show.KV("Fields merged", "%d, each with the catalog it came from", len(exact.Provenance)),
	)
}
