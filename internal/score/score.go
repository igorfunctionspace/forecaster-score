// Package score reconstructs net positions from a wallet's trades and turns
// resolved positions into forecasting-accuracy metrics (Brier, accuracy, edge).
//
// The core idea: the price a wallet paid for an outcome token is its implied
// forecast. Scored against the actual outcome, that measures how well they read
// probabilities — independent of how much money they made.
package score

import (
	"math"
	"sort"
	"strings"

	"forecaster-score/internal/polymarket"
)

// dustShares is the minimum net holding to count as "held to resolution".
const dustShares = 1.0

// thinSampleClusters: below this many independent markets, treat the score as
// for-fun only — too few bets to be statistically meaningful.
const thinSampleClusters = 30

// flipLedgerCap bounds how many ledger rows the trading view renders.
const flipLedgerCap = 60

// Position is a wallet's net exposure to one market outcome.
type Position struct {
	ConditionID  string
	OutcomeIndex int
	Title        string
	EventSlug    string
	AvgPrice     float64 // buy-weighted average entry price (the "forecast")
	NetShares    float64
	BoughtShares float64
	SoldShares   float64
	BoughtUSDC   float64
	SoldUSDC     float64
}

// Reconstruct folds trades into one net Position per (market, outcome).
func Reconstruct(trades []polymarket.Trade) []Position {
	type key struct {
		cid string
		idx int
	}
	m := make(map[key]*Position)
	for _, t := range trades {
		k := key{t.ConditionID, t.OutcomeIndex}
		p := m[k]
		if p == nil {
			p = &Position{
				ConditionID:  t.ConditionID,
				OutcomeIndex: t.OutcomeIndex,
				Title:        t.Title,
				EventSlug:    t.EventSlug,
			}
			m[k] = p
		}
		switch t.Side {
		case "BUY":
			p.BoughtShares += t.Shares
			p.BoughtUSDC += t.USDC
		case "SELL":
			p.SoldShares += t.Shares
			p.SoldUSDC += t.USDC
		}
	}
	out := make([]Position, 0, len(m))
	for _, p := range m {
		p.NetShares = p.BoughtShares - p.SoldShares
		if p.BoughtShares > 0 {
			p.AvgPrice = p.BoughtUSDC / p.BoughtShares
		}
		out = append(out, *p)
	}
	return out
}

// ScoredPosition is a resolved position with its outcome and per-position metrics.
type ScoredPosition struct {
	Position
	Outcome int     // 1 if the held side won, else 0
	Brier   float64 // (avgPrice - outcome)^2
	Edge    float64 // outcome - avgPrice
	PnL     float64 // realized $ on this market
}

// Scorecard is the full result for a wallet.
//
// It answers two different questions, and keeps them apart:
//
//   - Did you capture value? Total/Outcome/Market grade every parcel of shares
//     by what it exited at, whether that exit was a sale or a resolution.
//   - Were your beliefs true? N, Accuracy, Brier, Edge and the breakdowns grade
//     every token bought in a market that resolved, against what happened —
//     including tokens sold long before settlement.
type Scorecard struct {
	Wallet string

	// The headline, and its two components.
	Total   EdgeStats // every exit — this is the Forecaster Score
	Outcome EdgeStats // exits at resolution: you beat the world
	Market  EdgeStats // exits by selling: you beat the price

	ForecasterScore int // = Total.Score, kept flat for the share cards

	// The belief view: every token bought in a market that resolved.
	N          int // tokens graded
	Clusters   int // distinct events (correlated-bet adjusted N)
	Wins       int
	Accuracy   float64
	Brier      float64
	Edge       float64
	EdgeCILow  float64
	EdgeCIHigh float64

	PnL              float64 // total realised P&L across all exits (= Total.PnL)
	ThinSample       bool
	Truncated        bool // wallet exceeded the API history cap; score is approximate
	SkippedOpen      int  // tokens still held in markets not yet resolved
	SkippedAmbiguous int  // held through a resolution that was 50/50 or unclear
	UnbasisedSells   int  // sells with no matching buy — no cost basis to score
	ResolvedSells    int  // sold lots whose market has since resolved
	VindicatedSells  int  // ...of which the side held went on to win
	Verdict          string
	Positions        []ScoredPosition // worst-to-best by edge

	Calibration []Bucket // win-rate vs price-paid, fine buckets
	PriceGroups []Group  // longshot / middle / favorite
	Categories  []Group  // by topic (sports, crypto, ...)

	// highlights for the share cards
	BestCall *ScoredPosition // highest-edge position
	BadBeat  *ScoredPosition // priciest position that still lost (the "sure thing" that wasn't)

	Trading Trading // the "trader" lens — per-token buying, selling and claiming
	Persona string  // behavioural archetype from trade patterns (Market Maker, Longshot Merchant, …)
}

// VindicationRate is the share of profitable-market exits the world later agreed
// with — the honest counterweight to counting sales as skill.
func (s Scorecard) VindicationRate() float64 {
	if s.ResolvedSells == 0 {
		return 0
	}
	return float64(s.VindicatedSells) / float64(s.ResolvedSells)
}

// Flip is one market token's full lifecycle: what was bought, sold, held, claimed.
type Flip struct {
	Title     string
	AvgBuy    float64
	AvgSell   float64 // 0 if nothing sold
	Bought    float64 // shares
	Sold      float64 // shares
	Held      float64 // shares held to resolution
	Status    string  // "flipped" | "won" | "lost" | "open" | "mixed"
	Claim     float64 // $ redeemed at resolution (held winners)
	TradePnL  float64 // realised by selling before resolution
	SettlePnL float64 // realised at resolution on the held portion
	TotalPnL  float64
}

// Trading summarises the wallet as a trader (round-trips), not just a forecaster.
type Trading struct {
	RealizedPnL  float64 // booked by selling before resolution
	SettledPnL   float64 // booked at resolution on held positions
	TotalPnL     float64 // RealizedPnL + SettledPnL
	Volume       float64 // total USDC put to work (buys)
	Lines        int     // distinct market tokens touched
	RoundTrips   int     // tokens where some was sold before resolution
	FlipWins     int     // round-trips sold above average cost
	FlipWinRate  float64
	SoldFraction float64 // shares sold / shares bought — paper-hands index
	Flips        []Flip  // ledger, biggest movers first
	FlipCount    int     // total ledger rows (Flips may be capped for display)
}

// Bucket is one price band of the calibration chart.
type Bucket struct {
	Label    string
	N        int
	WinRate  float64 // actual fraction won
	AvgPrice float64 // mean price paid = the "fair" win-rate if perfectly calibrated
}

// Group is an accuracy+edge summary over a subset of positions.
type Group struct {
	Label   string
	N       int
	WinRate float64
	Edge    float64
}

// Build scores a wallet's trade history against market resolutions.
func Build(wallet string, trades []polymarket.Trade, resolutions map[string]polymarket.Resolution) Scorecard {
	sc := Scorecard{Wallet: wallet}
	positions := Reconstruct(trades)

	// ── the score: every parcel of shares, graded by what it exited at ──
	lots, ls := buildLots(trades, resolutions)
	sc.SkippedOpen = ls.SkippedOpen
	sc.SkippedAmbiguous = ls.SkippedAmbiguous
	sc.UnbasisedSells = ls.UnbasisedSells
	sc.ResolvedSells = ls.ResolvedSells
	sc.VindicatedSells = ls.VindicatedSells

	sc.Total = edgeStats(lots)
	sc.Outcome = edgeStats(filterLots(lots, LotResolved))
	sc.Market = edgeStats(filterLots(lots, LotSold))
	sc.ForecasterScore = sc.Total.Score
	sc.PnL = sc.Total.PnL

	if len(lots) == 0 {
		sc.Verdict = "Nothing has settled or been sold yet — no exits to score."
		return sc
	}

	// ── the belief view: every token bought in a market that resolved, graded
	// against what happened. Includes tokens sold before settlement, so the
	// wallet can't quietly drop the forecasts it would rather not have marked.
	clusters := make(map[string]struct{})
	var sumBrier, sumEdge float64
	var edges []float64

	for _, p := range positions {
		if p.BoughtShares <= 0 {
			continue // acquired by split/transfer — no entry price to score
		}
		res, ok := resolutions[p.ConditionID]
		if !ok || !res.Resolved || res.WinningIndex < 0 {
			continue // still open or ambiguous; counted by buildLots
		}
		o := 0
		if res.WinningIndex == p.OutcomeIndex {
			o = 1
		}
		brier := (p.AvgPrice - float64(o)) * (p.AvgPrice - float64(o))
		edge := float64(o) - p.AvgPrice
		held := math.Max(p.NetShares, 0)
		pnl := held*float64(o) + p.SoldUSDC - p.BoughtUSDC

		sc.N++
		sc.Wins += o
		sumBrier += brier
		sumEdge += edge
		edges = append(edges, edge)

		cl := p.EventSlug
		if cl == "" {
			cl = p.ConditionID
		}
		clusters[cl] = struct{}{}

		sp := p
		sc.Positions = append(sc.Positions, ScoredPosition{
			Position: sp, Outcome: o, Brier: brier, Edge: edge, PnL: pnl,
		})
	}

	if sc.N > 0 {
		sc.Clusters = len(clusters)
		sc.Accuracy = float64(sc.Wins) / float64(sc.N)
		sc.Brier = sumBrier / float64(sc.N)
		sc.Edge = sumEdge / float64(sc.N)
		sc.ThinSample = sc.Clusters < thinSampleClusters

		// 95% normal-approx confidence interval on mean edge.
		sc.EdgeCILow, sc.EdgeCIHigh = meanCI(edges, sc.Edge)

		sc.Calibration = calibration(sc.Positions)
		sc.PriceGroups = priceGroups(sc.Positions)
		sc.Categories = categories(sc.Positions)

		// highlights (compute before the sort; copy out so they stay valid)
		var best, bad *ScoredPosition
		for i := range sc.Positions {
			p := &sc.Positions[i]
			if best == nil || p.Edge > best.Edge {
				best = p
			}
			if p.Outcome == 0 && (bad == nil || p.AvgPrice > bad.AvgPrice) {
				bad = p
			}
		}
		if best != nil {
			b := *best
			sc.BestCall = &b
		}
		if bad != nil {
			b := *bad
			sc.BadBeat = &b
		}

		sort.Slice(sc.Positions, func(i, j int) bool {
			return sc.Positions[i].Edge < sc.Positions[j].Edge
		})
	} else {
		sc.ThinSample = true
	}

	sc.Trading = buildTrading(positions, resolutions)
	sc.Persona = classifyPersona(positions, sc.Trading)
	sc.Verdict = verdict(sc)
	return sc
}

// calibration buckets positions by price paid into 20¢ bands and reports the
// actual win-rate vs the mean price (the perfectly-calibrated win-rate).
func calibration(ps []ScoredPosition) []Bucket {
	labels := []string{"0–20¢", "20–40¢", "40–60¢", "60–80¢", "80–100¢"}
	var wins, sumP [5]float64
	var n [5]int
	for _, p := range ps {
		i := int(p.AvgPrice / 0.2)
		if i > 4 {
			i = 4
		}
		if i < 0 {
			i = 0
		}
		n[i]++
		wins[i] += float64(p.Outcome)
		sumP[i] += p.AvgPrice
	}
	var out []Bucket
	for i := range labels {
		if n[i] == 0 {
			continue
		}
		out = append(out, Bucket{
			Label:    labels[i],
			N:        n[i],
			WinRate:  wins[i] / float64(n[i]),
			AvgPrice: sumP[i] / float64(n[i]),
		})
	}
	return out
}

// priceGroups splits positions by conviction tier.
func priceGroups(ps []ScoredPosition) []Group {
	defs := []struct {
		label  string
		lo, hi float64
	}{
		{"Longshots (<20¢)", 0, 0.20},
		{"Middle (20–50¢)", 0.20, 0.50},
		{"Favorites (≥50¢)", 0.50, 1.01},
	}
	out := make([]Group, 0, len(defs))
	for _, d := range defs {
		var g Group
		var sumWin, sumEdge float64
		for _, p := range ps {
			if p.AvgPrice >= d.lo && p.AvgPrice < d.hi {
				g.N++
				sumWin += float64(p.Outcome)
				sumEdge += p.Edge
			}
		}
		if g.N == 0 {
			continue
		}
		g.Label = d.label
		g.WinRate = sumWin / float64(g.N)
		g.Edge = sumEdge / float64(g.N)
		out = append(out, g)
	}
	return out
}

// categories groups positions by topic, inferred from the market title.
func categories(ps []ScoredPosition) []Group {
	agg := map[string]*Group{}
	order := []string{}
	for _, p := range ps {
		cat := classify(p.Title)
		g := agg[cat]
		if g == nil {
			g = &Group{Label: cat}
			agg[cat] = g
			order = append(order, cat)
		}
		g.N++
		g.WinRate += float64(p.Outcome) // sum for now
		g.Edge += p.Edge
	}
	out := make([]Group, 0, len(order))
	for _, c := range order {
		g := agg[c]
		g.WinRate /= float64(g.N)
		g.Edge /= float64(g.N)
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].N > out[j].N })
	return out
}

// classify buckets a market into a coarse topic from keywords in its title.
func classify(title string) string {
	t := strings.ToLower(title)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(t, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("bitcoin", "btc", "ethereum", " eth ", "solana", "crypto", "fdv", "market cap", "token", "coin", "dogecoin", "xrp"):
		return "Crypto"
	case has("trump", "election", "president", "senate", "congress", "supreme leader", "gaza", "israel", "military", " war", "putin", "biden", "khamenei", "venezuela", "nato", "minister"):
		return "Politics"
	case has(" vs.", " vs ", "premier league", "super bowl", "nba", "nfl", "world cup", "champion", "chess", "ufc", "dodgers", "playoff", "grand prix", "match"):
		return "Sports"
	case has("best picture", "oscar", "academy award", "grammy", "movie", "album", "tweets", "box office", "rotten tomatoes", "spotify"):
		return "Culture"
	default:
		return "Other"
	}
}

// buildTrading folds every position (not just resolution-held ones) into a
// trader's-eye view: realised P&L from selling, settlement P&L from holding, and
// a per-token ledger of buy / sell / claim.
func buildTrading(positions []Position, resolutions map[string]polymarket.Resolution) Trading {
	var t Trading
	var boughtSh, soldSh float64
	for _, p := range positions {
		if p.BoughtShares <= 0 {
			continue // acquired via split/transfer — no cost basis to reason about
		}
		avgBuy := p.AvgPrice
		var avgSell float64
		if p.SoldShares > 0 {
			avgSell = p.SoldUSDC / p.SoldShares
		}
		held := p.NetShares
		if held < dustShares {
			held = 0
		}

		f := Flip{
			Title: p.Title, AvgBuy: avgBuy, AvgSell: avgSell,
			Bought: p.BoughtShares, Sold: p.SoldShares, Held: held,
			TradePnL: p.SoldUSDC - p.SoldShares*avgBuy, // booked by selling
		}
		res, ok := resolutions[p.ConditionID]
		resolved := ok && res.Resolved && res.WinningIndex >= 0
		switch {
		case held >= dustShares && resolved:
			o := 0.0
			if res.WinningIndex == p.OutcomeIndex {
				o = 1
			}
			f.Claim = held * o
			f.SettlePnL = f.Claim - held*avgBuy
			switch {
			case p.SoldShares >= dustShares:
				f.Status = "mixed"
			case o == 1:
				f.Status = "won"
			default:
				f.Status = "lost"
			}
		case held >= dustShares:
			f.Status = "open"
		default:
			f.Status = "flipped"
		}
		f.TotalPnL = f.TradePnL + f.SettlePnL

		t.Volume += p.BoughtUSDC
		t.Lines++
		boughtSh += p.BoughtShares
		soldSh += p.SoldShares
		t.RealizedPnL += f.TradePnL
		t.SettledPnL += f.SettlePnL
		if p.SoldShares >= dustShares {
			t.RoundTrips++
			if avgSell > avgBuy {
				t.FlipWins++
			}
		}
		t.Flips = append(t.Flips, f)
	}
	t.TotalPnL = t.RealizedPnL + t.SettledPnL
	if t.RoundTrips > 0 {
		t.FlipWinRate = float64(t.FlipWins) / float64(t.RoundTrips)
	}
	if boughtSh > 0 {
		t.SoldFraction = soldSh / boughtSh
	}
	t.FlipCount = len(t.Flips)
	sort.Slice(t.Flips, func(i, j int) bool {
		return math.Abs(t.Flips[i].TotalPnL) > math.Abs(t.Flips[j].TotalPnL)
	})
	if len(t.Flips) > flipLedgerCap {
		t.Flips = t.Flips[:flipLedgerCap]
	}
	return t
}

// classifyPersona picks a behavioural archetype from how the wallet trades —
// independent of skill. Names are placeholders, to wordsmith.
func classifyPersona(positions []Position, t Trading) string {
	if t.Lines == 0 {
		return "Tourist"
	}
	// both-sides ratio: markets where the wallet traded more than one outcome token
	sides := map[string]map[int]bool{}
	var cheap, fav, tot int
	for _, p := range positions {
		if p.BoughtShares <= 0 {
			continue
		}
		m := sides[p.ConditionID]
		if m == nil {
			m = map[int]bool{}
			sides[p.ConditionID] = m
		}
		m[p.OutcomeIndex] = true
		tot++
		if p.AvgPrice < 0.20 {
			cheap++
		} else if p.AvgPrice > 0.60 {
			fav++
		}
	}
	bothSides := 0
	for _, m := range sides {
		if len(m) > 1 {
			bothSides++
		}
	}
	bsr := 0.0
	if len(sides) > 0 {
		bsr = float64(bothSides) / float64(len(sides))
	}
	avgBet := 0.0
	if t.Lines > 0 {
		avgBet = t.Volume / float64(t.Lines)
	}
	cheapFrac, favFrac := 0.0, 0.0
	if tot > 0 {
		cheapFrac = float64(cheap) / float64(tot)
		favFrac = float64(fav) / float64(tot)
	}

	switch {
	case t.SoldFraction > 0.80 && bsr > 0.50 && t.Lines >= 10:
		return "Market Maker"
	case bsr > 0.45 && t.Lines >= 6:
		return "Arbitrageur"
	case avgBet >= 250:
		return "Whale"
	case cheapFrac > 0.50:
		return "Longshot Merchant"
	case favFrac > 0.50:
		return "Favourite Masher"
	case t.SoldFraction > 0.50:
		return "Paper Hands"
	case t.SoldFraction < 0.15:
		return "Diamond Hands"
	case t.Lines < 8:
		return "Tourist"
	default:
		return "Trader"
	}
}

func meanCI(xs []float64, mean float64) (lo, hi float64) {
	n := float64(len(xs))
	if n < 2 {
		return mean, mean
	}
	var ss float64
	for _, x := range xs {
		d := x - mean
		ss += d * d
	}
	std := math.Sqrt(ss / (n - 1))
	margin := 1.96 * std / math.Sqrt(n)
	return mean - margin, mean + margin
}

// verdict reads the two components rather than the headline, because the
// interesting thing about a wallet is usually which of the two skills it has.
// Being right about the world and being early to the price come apart.
func verdict(sc Scorecard) string {
	outcome, market := sc.Outcome.Score >= 50, sc.Market.Score >= 50
	hasOutcome, hasMarket := sc.Outcome.Lots > 0, sc.Market.Lots > 0

	var base string
	switch {
	case !hasMarket:
		if outcome {
			base = "A holder, and a good one. You buy and wait, and the outcomes come in above the prices you paid."
		} else {
			base = "A holder who overpays. You buy and wait, and the outcomes land below the prices you paid."
		}
	case !hasOutcome:
		if market {
			base = "Pure trader — you've never held one to settlement, but the prices you sell into beat the ones you bought at."
		} else {
			base = "Pure trader, and selling badly — you exit below what you paid to get in."
		}
	case outcome && market:
		base = "The complete article. Right about the world, and early to the price — your edge shows up both in what settles and in what you sell."
	case outcome && !market:
		base = "Good calls, poor exits. What you hold resolves in your favour, but you sell your winners too cheaply — the patience is worth more than the trading."
	case !outcome && market:
		base = "Sharp tape, wrong world. You find mispricings and the market comes round to you — but the ones you hold to the end don't vindicate you. You trade better than you forecast."
	default:
		base = "You overpay. Both what you sell and what you hold come in below the prices you paid — classic longshot overpaying."
	}

	if sc.ThinSample {
		base += " (Thin sample — fewer than 30 independent markets, so treat this as for fun, not gospel.)"
	}
	return base
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
