// Command forecaster-score serves (and CLI-computes) a Polymarket wallet's
// forecasting-accuracy scorecard: Brier, accuracy, and edge — how well it reads
// probabilities, separate from PnL.
package main

import (
	"embed"
	"flag"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"

	"forecaster-score/internal/polymarket"
	"forecaster-score/internal/score"
)

//go:embed templates/*.html
var templatesFS embed.FS

var tmpl = template.Must(template.New("").Funcs(funcMap).ParseFS(templatesFS, "templates/*.html"))

var addrRe = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)

func main() {
	wallet := flag.String("wallet", "", "score this wallet on the CLI and exit")
	addr := flag.String("addr", ":8080", "HTTP listen address")
	flag.Parse()

	app := &app{client: polymarket.New(), resCache: map[string]polymarket.Resolution{}}

	if *wallet != "" {
		card, err := app.score(*wallet)
		if err != nil {
			log.Fatalf("score: %v", err)
		}
		printCard(card)
		return
	}

	http.HandleFunc("/", app.handleArcade)       // sleek score reveal
	http.HandleFunc("/degen", app.handleDegen)   // degenerate meme mode
	http.HandleFunc("/play", app.handlePlay)     // result fragment (HTMX) — sleek or degen
	http.HandleFunc("/report", app.handleReport) // full "statistics paper"
	http.HandleFunc("/score", app.handleScore)   // paper result fragment (HTMX)
	log.Printf("forecaster-score listening on %s", *addr)
	log.Fatal(http.ListenAndServe(*addr, nil))
}

type app struct {
	client   *polymarket.Client
	mu       sync.Mutex
	resCache map[string]polymarket.Resolution // conditionId -> resolution (immutable once resolved)
}

// score pulls trades, reconstructs positions, fetches (and caches) resolutions,
// and returns the scorecard.
func (a *app) score(wallet string) (score.Scorecard, error) {
	wallet = strings.TrimSpace(wallet)
	trades, truncated, err := a.client.Trades(wallet)
	if err != nil {
		return score.Scorecard{}, err
	}
	// Collect condition IDs we don't already have resolutions cached for.
	a.mu.Lock()
	var miss []string
	for _, t := range trades {
		if _, ok := a.resCache[t.ConditionID]; !ok {
			miss = append(miss, t.ConditionID)
		}
	}
	a.mu.Unlock()

	if len(miss) > 0 {
		fetched, err := a.client.Resolutions(dedupe(miss))
		if err != nil {
			return score.Scorecard{}, err
		}
		a.mu.Lock()
		for id, r := range fetched {
			a.resCache[id] = r
		}
		a.mu.Unlock()
	}

	a.mu.Lock()
	resolutions := make(map[string]polymarket.Resolution, len(trades))
	for _, t := range trades {
		if r, ok := a.resCache[t.ConditionID]; ok {
			resolutions[t.ConditionID] = r
		}
	}
	a.mu.Unlock()

	card := score.Build(wallet, trades, resolutions)
	card.Truncated = truncated
	return card, nil
}

func (a *app) handleArcade(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	render(w, "arcade.html", struct{ Wallet string }{strings.TrimSpace(r.URL.Query().Get("wallet"))})
}

// handleDegen serves the degenerate meme-mode page.
func (a *app) handleDegen(w http.ResponseWriter, r *http.Request) {
	render(w, "degen.html", struct{ Wallet string }{strings.TrimSpace(r.URL.Query().Get("wallet"))})
}

// handlePlay returns the result fragment — sleek card, or degen card when ?mode=degen.
func (a *app) handlePlay(w http.ResponseWriter, r *http.Request) {
	tmpl := "play.html"
	if r.URL.Query().Get("mode") == "degen" {
		tmpl = "degencard.html"
	}
	a.fragment(w, r, tmpl)
}

// handleScore returns the statistics-paper result fragment.
func (a *app) handleScore(w http.ResponseWriter, r *http.Request) {
	a.fragment(w, r, "scorecard.html")
}

// fragment validates the wallet, scores it, and renders the given result template.
func (a *app) fragment(w http.ResponseWriter, r *http.Request, tmplName string) {
	wallet := strings.TrimSpace(r.URL.Query().Get("wallet"))
	if !addrRe.MatchString(wallet) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `<div class="err">That doesn't look like a wallet address (expected 0x + 40 hex chars).</div>`)
		return
	}
	card, err := a.score(wallet)
	if err != nil {
		log.Printf("score %s: %v", wallet, err)
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, `<div class="err">Couldn't reach Polymarket right now. Try again in a moment.</div>`)
		return
	}
	render(w, tmplName, card)
}

// handleReport serves the full statistics paper, rendering results inline when a
// valid ?wallet= is present (so the "full report" link loads complete).
func (a *app) handleReport(w http.ResponseWriter, r *http.Request) {
	data := struct {
		Wallet string
		Card   *score.Scorecard
	}{Wallet: strings.TrimSpace(r.URL.Query().Get("wallet"))}
	if addrRe.MatchString(data.Wallet) {
		if card, err := a.score(data.Wallet); err != nil {
			log.Printf("report %s: %v", data.Wallet, err)
		} else {
			data.Card = &card
		}
	}
	render(w, "report.html", data)
}

func render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tmpl.ExecuteTemplate(w, name, data); err != nil {
		log.Printf("render %s: %v", name, err)
	}
}

func dedupe(in []string) []string {
	seen := map[string]struct{}{}
	out := in[:0]
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// printCard renders a scorecard to stdout for CLI use.
func printCard(c score.Scorecard) {
	fmt.Printf("\nForecaster Score for %s\n", c.Wallet)
	fmt.Println(strings.Repeat("-", 68))
	if c.Total.Lots == 0 {
		fmt.Println(c.Verdict)
		fmt.Printf("(%d open, %d ambiguous)\n", c.SkippedOpen, c.SkippedAmbiguous)
		return
	}

	fmt.Printf("%-14s %5s  %9s  %7s  %7s  %11s\n", "", "SCORE", "WGT EDGE", "EFF N", "LOTS", "P&L")
	row := func(label string, e score.EdgeStats) {
		fmt.Printf("%-14s %5d  %+9.4f  %7.1f  %7d  %11s\n",
			label, e.Score, e.WeightedEdge, e.EffN, e.Lots, money(e.PnL))
	}
	row("Total edge", c.Total)
	row("  Outcome", c.Outcome)
	row("  Market", c.Market)
	fmt.Println()
	if c.ResolvedSells > 0 {
		fmt.Printf("Vindication      : %.0f%%  (%d/%d sold positions the world later agreed with)\n",
			c.VindicationRate()*100, c.VindicatedSells, c.ResolvedSells)
	}
	if c.N == 0 {
		fmt.Println("No markets resolved yet — calibration unavailable.")
		fmt.Printf("\n%s\n", c.Verdict)
		return
	}
	fmt.Printf("Accuracy         : %.1f%%  (%d/%d won)\n", c.Accuracy*100, c.Wins, c.N)
	fmt.Printf("Brier            : %.4f   (0 perfect, 0.25 coin-flip)\n", c.Brier)
	fmt.Printf("Edge / share     : %+.4f   (95%% CI %+.4f .. %+.4f)\n", c.Edge, c.EdgeCILow, c.EdgeCIHigh)
	fmt.Printf("Sample           : %d tokens across %d markets%s\n", c.N, c.Clusters,
		map[bool]string{true: "  [THIN SAMPLE]", false: ""}[c.ThinSample])
	fmt.Printf("Skipped          : %d open, %d ambiguous, %d without cost basis\n",
		c.SkippedOpen, c.SkippedAmbiguous, c.UnbasisedSells)
	if c.Truncated {
		fmt.Printf("NOTE             : heavy trader — history capped by API, score is approximate\n")
	}
	fmt.Printf("\n%s\n", c.Verdict)

	// Show the 5 best and 5 worst calls.
	ps := c.Positions
	fmt.Println("\nWorst calls:")
	for _, p := range ps[:min(5, len(ps))] {
		fmt.Printf("  %+.3f  paid %4.1f¢  %s  %s\n", p.Edge, p.AvgPrice*100, wl(p.Outcome), trunc(p.Title, 50))
	}
	if len(ps) > 5 {
		fmt.Println("Best calls:")
		best := append([]score.ScoredPosition(nil), ps...)
		sort.Slice(best, func(i, j int) bool { return best[i].Edge > best[j].Edge })
		for _, p := range best[:min(5, len(best))] {
			fmt.Printf("  %+.3f  paid %4.1f¢  %s  %s\n", p.Edge, p.AvgPrice*100, wl(p.Outcome), trunc(p.Title, 50))
		}
	}
}

// money formats a signed dollar amount for the CLI table.
func money(f float64) string {
	if f < 0 {
		return fmt.Sprintf("-$%.2f", -f)
	}
	return fmt.Sprintf("$%.2f", f)
}

func wl(o int) string {
	if o == 1 {
		return "WON "
	}
	return "LOST"
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n-1] + "…"
	}
	return s
}
