package score

import (
	"math"
	"sort"

	"forecaster-score/internal/polymarket"
)

// The unifying idea of this file: every share bought eventually exits, and a
// resolution is just a forced sale at 100¢ or 0¢. That lets one rule score both
// halves of a wallet's behaviour —
//
//	edge per share = exit price − entry price
//
// — in a single unit (cents of mispricing captured), whether the shares were
// sold to another trader or handed to the resolver.
//
// Scoring only the held-to-resolution half, as this tool used to, lets a wallet
// choose which of its own forecasts get graded: sell a sliding position and that
// call is never marked. Matching every buy to an exit closes that hole.

// LotKind distinguishes how a parcel of shares left the book.
type LotKind int

const (
	LotResolved LotKind = iota // exited at 1.00 / 0.00 when the market settled
	LotSold                    // exited at a sale price before resolution
)

// Lot is one parcel of shares with an entry price and an exit price.
type Lot struct {
	ConditionID  string
	OutcomeIndex int
	Title        string
	EventSlug    string
	Kind         LotKind
	Shares       float64
	Entry        float64 // price paid for this parcel
	Exit         float64 // sale price, or 1/0 at resolution
	OpenedAt     int64
	ClosedAt     int64
	Vindicated   *bool // sold lots in resolved markets: did the side we held go on to win?
}

// Edge is the mispricing captured per share.
func (l Lot) Edge() float64 { return l.Exit - l.Entry }

// Capital is the dollars that were riding on this parcel.
func (l Lot) Capital() float64 { return l.Shares * l.Entry }

// PnL is the dollars the parcel actually made or lost.
func (l Lot) PnL() float64 { return l.Shares * l.Edge() }

// LotStats counts what could not be turned into a scoreable lot.
type LotStats struct {
	SkippedOpen      int // tokens still held in markets that haven't resolved
	SkippedAmbiguous int // tokens held in markets that resolved 50/50 or unclear
	UnbasisedSells   int // sells with no matching buy (split/merge/transfer — no cost basis)
	ResolvedSells    int // sold lots whose market has since resolved
	VindicatedSells  int // ...of which the side we held went on to win
}

// parcel is an unmatched buy waiting for an exit.
type parcel struct {
	shares float64
	price  float64
	ts     int64
}

// buildLots matches every buy to an exit, FIFO, and returns one Lot per matched
// parcel. FIFO rather than average cost so that buy-sell-rebuy reads as two
// distinct forecasts instead of one smeared entry price; total P&L is identical
// either way, only the attribution between lots differs.
func buildLots(trades []polymarket.Trade, resolutions map[string]polymarket.Resolution) ([]Lot, LotStats) {
	type key struct {
		cid string
		idx int
	}

	groups := map[key][]polymarket.Trade{}
	order := []key{}
	for _, t := range trades {
		if t.Shares <= 0 {
			continue
		}
		k := key{t.ConditionID, t.OutcomeIndex}
		if _, seen := groups[k]; !seen {
			order = append(order, k)
		}
		groups[k] = append(groups[k], t)
	}

	var lots []Lot
	var stats LotStats

	for _, k := range order {
		ts := groups[k]
		sort.SliceStable(ts, func(i, j int) bool { return ts[i].Timestamp < ts[j].Timestamp })

		res, hasRes := resolutions[k.cid]
		resolved := hasRes && res.Resolved && res.WinningIndex >= 0
		ambiguous := hasRes && res.Resolved && res.WinningIndex < 0
		won := resolved && res.WinningIndex == k.idx

		meta := ts[0] // title/slug are per-market, any trade will do

		var queue []parcel
		for _, t := range ts {
			price := t.USDC / t.Shares
			switch t.Side {
			case "BUY":
				queue = append(queue, parcel{shares: t.Shares, price: price, ts: t.Timestamp})
			case "SELL":
				remaining := t.Shares
				for remaining > 0 && len(queue) > 0 {
					p := &queue[0]
					matched := math.Min(remaining, p.shares)
					if matched >= dustShares {
						l := Lot{
							ConditionID: k.cid, OutcomeIndex: k.idx,
							Title: meta.Title, EventSlug: meta.EventSlug,
							Kind:   LotSold,
							Shares: matched, Entry: p.price, Exit: price,
							OpenedAt: p.ts, ClosedAt: t.Timestamp,
						}
						if resolved {
							v := won
							l.Vindicated = &v
							stats.ResolvedSells++
							if v {
								stats.VindicatedSells++
							}
						}
						lots = append(lots, l)
					}
					remaining -= matched
					p.shares -= matched
					if p.shares <= 0 {
						queue = queue[1:]
					}
				}
				if remaining >= dustShares {
					// Shares we never saw bought — acquired by split, merge or
					// transfer. There is no entry price to score against, so
					// they are counted and left out rather than guessed at.
					stats.UnbasisedSells++
				}
			}
		}

		var held float64
		for _, p := range queue {
			held += p.shares
		}
		if held < dustShares {
			continue
		}
		switch {
		case resolved:
			exit := 0.0
			if won {
				exit = 1.0
			}
			for _, p := range queue {
				if p.shares < dustShares {
					continue
				}
				lots = append(lots, Lot{
					ConditionID: k.cid, OutcomeIndex: k.idx,
					Title: meta.Title, EventSlug: meta.EventSlug,
					Kind:   LotResolved,
					Shares: p.shares, Entry: p.price, Exit: exit,
					OpenedAt: p.ts,
				})
			}
		case ambiguous:
			stats.SkippedAmbiguous++
		default:
			stats.SkippedOpen++
		}
	}

	return lots, stats
}

// filterLots returns the lots of one kind.
func filterLots(lots []Lot, kind LotKind) []Lot {
	out := make([]Lot, 0, len(lots))
	for _, l := range lots {
		if l.Kind == kind {
			out = append(out, l)
		}
	}
	return out
}

// EdgeStats is a scored set of lots: the headline 0–100 grade plus the working
// that produced it, so the number on the card can be traced to numbers on the page.
type EdgeStats struct {
	Score        int     // 0..100; 50 = priced fairly, above = foresight, below = overpaying
	WeightedEdge float64 // √capital-weighted mean edge — what the score is built from
	MeanEdge     float64 // plain unweighted mean edge, for contrast
	EffN         float64 // Kish effective sample size
	Lots         int
	Shares       float64
	Capital      float64 // dollars put at risk
	PnL          float64 // dollars made or lost
	CILow        float64
	CIHigh       float64
}

// edgeStats grades a set of lots. Edge is weighted by √capital so bigger bets
// count more without one bet dominating, then shrunk toward 50 by the effective
// sample size so a record resting on a handful of parcels stays modest.
func edgeStats(lots []Lot) EdgeStats {
	const shrinkK = 25.0 // parcels needed before the score is trusted at ~half strength
	const spread = 250.0 // maps edge → 0–100 (±0.20 edge ≈ full range from 50)

	st := EdgeStats{Score: 50}
	var sumW, sumWE, sumW2, sumE float64
	var edges []float64

	for _, l := range lots {
		c := l.Capital()
		if c <= 0 {
			continue // free shares: nothing was risked, so nothing to grade
		}
		w := math.Sqrt(c) // diminishing weight: a $100 bet ≈ 10× a $1 bet
		e := l.Edge()
		sumW += w
		sumWE += w * e
		sumW2 += w * w
		sumE += e
		edges = append(edges, e)

		st.Lots++
		st.Shares += l.Shares
		st.Capital += c
		st.PnL += l.PnL()
	}
	if st.Lots == 0 || sumW == 0 {
		return st
	}

	st.MeanEdge = sumE / float64(st.Lots)
	st.WeightedEdge = sumWE / sumW
	st.EffN = sumW * sumW / sumW2
	adj := st.WeightedEdge * st.EffN / (st.EffN + shrinkK)
	st.Score = clamp(int(math.Round(50+spread*adj)), 0, 100)
	st.CILow, st.CIHigh = meanCI(edges, st.MeanEdge)
	return st
}
