package score

import (
	"fmt"
	"math"
	"testing"

	"forecaster-score/internal/polymarket"
)

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// buy/sell build a trade at a given price; timestamps order the FIFO queue.
func buy(cid string, idx int, ts int64, shares, price float64) polymarket.Trade {
	return polymarket.Trade{
		ConditionID: cid, OutcomeIndex: idx, Title: cid, EventSlug: cid,
		Side: "BUY", Shares: shares, USDC: shares * price, Timestamp: ts,
	}
}

func sell(cid string, idx int, ts int64, shares, price float64) polymarket.Trade {
	t := buy(cid, idx, ts, shares, price)
	t.Side = "SELL"
	return t
}

func won(cid string, idx int) polymarket.Resolution {
	return polymarket.Resolution{ConditionID: cid, Resolved: true, WinningIndex: idx}
}

func TestClassifyPersona(t *testing.T) {
	// Market maker: flips both sides of many markets, sells almost everything.
	var mm []Position
	for i := 0; i < 12; i++ {
		cid := fmt.Sprintf("c%d", i)
		mm = append(mm, Position{ConditionID: cid, OutcomeIndex: 0, BoughtShares: 100, AvgPrice: 0.5})
		mm = append(mm, Position{ConditionID: cid, OutcomeIndex: 1, BoughtShares: 100, AvgPrice: 0.5})
	}
	if g := classifyPersona(mm, Trading{Lines: 24, SoldFraction: 0.9, Volume: 2400}); g != "Market Maker" {
		t.Errorf("MM persona = %q, want Market Maker", g)
	}

	// Longshot merchant: mostly cheap (<20¢) one-sided bets, holds.
	var ls []Position
	for i := 0; i < 12; i++ {
		ls = append(ls, Position{ConditionID: fmt.Sprintf("d%d", i), OutcomeIndex: 0, BoughtShares: 100, AvgPrice: 0.08})
	}
	if g := classifyPersona(ls, Trading{Lines: 12, SoldFraction: 0.05, Volume: 96}); g != "Longshot Merchant" {
		t.Errorf("longshot persona = %q, want Longshot Merchant", g)
	}
}

func TestReconstructNetsBuysAndSells(t *testing.T) {
	trades := []polymarket.Trade{
		{ConditionID: "c1", OutcomeIndex: 0, Side: "BUY", Shares: 100, USDC: 20}, // 0.20
		{ConditionID: "c1", OutcomeIndex: 0, Side: "BUY", Shares: 100, USDC: 40}, // 0.40
		{ConditionID: "c1", OutcomeIndex: 0, Side: "SELL", Shares: 50, USDC: 25},
	}
	pos := Reconstruct(trades)
	if len(pos) != 1 {
		t.Fatalf("want 1 position, got %d", len(pos))
	}
	p := pos[0]
	if !approx(p.AvgPrice, 0.30) { // 60 usdc / 200 shares
		t.Errorf("avgPrice = %v, want 0.30", p.AvgPrice)
	}
	if !approx(p.NetShares, 150) {
		t.Errorf("netShares = %v, want 150", p.NetShares)
	}
}

// Buy-sell-rebuy is two distinct forecasts, not one smeared entry price.
func TestBuildLotsFIFO(t *testing.T) {
	trades := []polymarket.Trade{
		buy("m", 0, 1, 100, 0.30),
		sell("m", 0, 2, 100, 0.60),
		buy("m", 0, 3, 100, 0.55),
	}
	lots, _ := buildLots(trades, map[string]polymarket.Resolution{"m": won("m", 0)})

	if len(lots) != 2 {
		t.Fatalf("lots = %d, want 2: %+v", len(lots), lots)
	}
	sold, held := lots[0], lots[1]
	if sold.Kind != LotSold || !approx(sold.Entry, 0.30) || !approx(sold.Exit, 0.60) {
		t.Errorf("sold lot = %+v, want entry 0.30 exit 0.60", sold)
	}
	if !approx(sold.Edge(), 0.30) {
		t.Errorf("sold edge = %v, want 0.30 (not a blended 0.175)", sold.Edge())
	}
	if held.Kind != LotResolved || !approx(held.Entry, 0.55) || !approx(held.Exit, 1.0) {
		t.Errorf("held lot = %+v, want entry 0.55 exit 1.00", held)
	}
	if !approx(held.Edge(), 0.45) {
		t.Errorf("held edge = %v, want 0.45", held.Edge())
	}
}

// FIFO only changes how P&L is attributed between lots, never the total — so
// the lot view and the per-token trading view must always reconcile.
func TestLotPnLReconcilesWithTrading(t *testing.T) {
	trades := []polymarket.Trade{
		buy("m", 0, 1, 100, 0.30),
		sell("m", 0, 2, 100, 0.60),
		buy("m", 0, 3, 100, 0.55),
		buy("n", 1, 4, 200, 0.40),
		sell("n", 1, 5, 50, 0.20),
	}
	res := map[string]polymarket.Resolution{"m": won("m", 0), "n": won("n", 0)} // n: held side 1 lost
	sc := Build("0x", trades, res)

	if !approx(sc.Total.PnL, sc.Trading.TotalPnL) {
		t.Errorf("lot P&L = %v, trading P&L = %v — must reconcile", sc.Total.PnL, sc.Trading.TotalPnL)
	}
	if !approx(sc.Total.PnL, sc.Outcome.PnL+sc.Market.PnL) {
		t.Errorf("total %v != outcome %v + market %v", sc.Total.PnL, sc.Outcome.PnL, sc.Market.PnL)
	}
}

func TestBuildDecomposition(t *testing.T) {
	// Held to resolution only: there is no market component.
	holdOnly := Build("0x", []polymarket.Trade{buy("m", 0, 1, 100, 0.40)},
		map[string]polymarket.Resolution{"m": won("m", 0)})
	if holdOnly.Market.Lots != 0 {
		t.Errorf("market lots = %d, want 0", holdOnly.Market.Lots)
	}
	if holdOnly.Total.Score != holdOnly.Outcome.Score {
		t.Errorf("total %d != outcome %d when nothing was sold", holdOnly.Total.Score, holdOnly.Outcome.Score)
	}

	// Sold out entirely in a market that never resolved: only a market component.
	sellOnly := Build("0x", []polymarket.Trade{
		buy("u", 0, 1, 100, 0.20), sell("u", 0, 2, 100, 0.35),
	}, map[string]polymarket.Resolution{})
	if sellOnly.Outcome.Lots != 0 {
		t.Errorf("outcome lots = %d, want 0", sellOnly.Outcome.Lots)
	}
	if sellOnly.Total.Score != sellOnly.Market.Score {
		t.Errorf("total %d != market %d when nothing settled", sellOnly.Total.Score, sellOnly.Market.Score)
	}
	if sellOnly.Total.Score <= 50 {
		t.Errorf("selling 20¢ → 35¢ scored %d, want > 50", sellOnly.Total.Score)
	}
}

// The bug this redesign exists to fix: a wallet used to be able to hide its bad
// forecasts by selling them before settlement, leaving only winners to be graded.
func TestDumpedLosersStillCount(t *testing.T) {
	var trades []polymarket.Trade
	res := map[string]polymarket.Resolution{}
	var ts int64
	for i := 0; i < 5; i++ { // five winners, held to the end
		cid := fmt.Sprintf("w%d", i)
		ts++
		trades = append(trades, buy(cid, 0, ts, 100, 0.50))
		res[cid] = won(cid, 0)
	}
	for i := 0; i < 5; i++ { // five losers, dumped at a small loss before settling
		cid := fmt.Sprintf("l%d", i)
		ts++
		trades = append(trades, buy(cid, 0, ts, 100, 0.50), sell(cid, 0, ts+100, 100, 0.45))
		res[cid] = won(cid, 1) // the side held lost
	}
	sc := Build("0x", trades, res)

	if sc.Market.Lots != 5 {
		t.Fatalf("market lots = %d, want the 5 dumped losers", sc.Market.Lots)
	}
	if sc.Market.WeightedEdge >= 0 {
		t.Errorf("dumped losers have edge %v, want negative", sc.Market.WeightedEdge)
	}
	if sc.Total.Score >= sc.Outcome.Score {
		t.Errorf("total %d >= outcome-only %d — dumped losers are not dragging the score down",
			sc.Total.Score, sc.Outcome.Score)
	}
	// They also have to show up in the belief view, not just the score.
	if sc.N != 10 {
		t.Errorf("N = %d, want 10 — sold tokens still get graded against resolution", sc.N)
	}
	if sc.Wins != 5 {
		t.Errorf("wins = %d, want 5", sc.Wins)
	}
}

// Selling into a market that later resolves against you is still market edge,
// but it is not vindicated — the two claims are tracked separately.
func TestVindication(t *testing.T) {
	trades := []polymarket.Trade{
		buy("a", 0, 1, 100, 0.30), sell("a", 0, 2, 100, 0.95), // sold high, resolves NO
		buy("b", 0, 1, 100, 0.30), sell("b", 0, 2, 100, 0.70), // sold high, resolves YES
	}
	res := map[string]polymarket.Resolution{"a": won("a", 1), "b": won("b", 0)}
	sc := Build("0x", trades, res)

	if sc.ResolvedSells != 2 || sc.VindicatedSells != 1 {
		t.Errorf("vindication = %d/%d, want 1/2", sc.VindicatedSells, sc.ResolvedSells)
	}
	if !approx(sc.VindicationRate(), 0.5) {
		t.Errorf("vindication rate = %v, want 0.5", sc.VindicationRate())
	}
	if sc.Market.WeightedEdge <= 0 {
		t.Errorf("market edge = %v, want positive — both sales beat their entry", sc.Market.WeightedEdge)
	}
}

func TestUnbasisedSellsAreNotScored(t *testing.T) {
	// A sell with no matching buy: shares arrived by split/merge/transfer.
	lots, stats := buildLots([]polymarket.Trade{sell("m", 0, 1, 100, 0.60)}, nil)
	if len(lots) != 0 {
		t.Errorf("lots = %d, want 0 — no cost basis to score against", len(lots))
	}
	if stats.UnbasisedSells != 1 {
		t.Errorf("unbasisedSells = %d, want 1", stats.UnbasisedSells)
	}
}

func TestBuildMetrics(t *testing.T) {
	trades := []polymarket.Trade{
		buy("win", 0, 1, 100, 0.20), // cheap winner: great call
		buy("lose", 1, 2, 50, 0.80), // dear loser: bad call
	}
	res := map[string]polymarket.Resolution{
		"win":  won("win", 0),
		"lose": won("lose", 0), // held index 1 => lost
	}
	sc := Build("0xtest", trades, res)

	if sc.N != 2 {
		t.Fatalf("N = %d, want 2", sc.N)
	}
	if !approx(sc.Accuracy, 0.5) {
		t.Errorf("accuracy = %v, want 0.5", sc.Accuracy)
	}
	// Brier: (0.2-1)^2=0.64 ; (0.8-0)^2=0.64 ; mean 0.64
	if !approx(sc.Brier, 0.64) {
		t.Errorf("brier = %v, want 0.64", sc.Brier)
	}
	// Edge: (1-0.2)=0.8 ; (0-0.8)=-0.8 ; mean 0
	if !approx(sc.Edge, 0.0) {
		t.Errorf("edge = %v, want 0", sc.Edge)
	}
	if sc.Clusters != 2 {
		t.Errorf("clusters = %d, want 2", sc.Clusters)
	}
	// PnL: win = 100*1 - 20 = 80 ; lose = -40 ; total 40
	if !approx(sc.PnL, 40) {
		t.Errorf("pnl = %v, want 40", sc.PnL)
	}
}

func TestBuildSkipsOpenAndAmbiguous(t *testing.T) {
	trades := []polymarket.Trade{
		buy("open", 0, 1, 100, 0.5),
		buy("amb", 0, 2, 100, 0.5),
	}
	res := map[string]polymarket.Resolution{
		"amb": {ConditionID: "amb", Resolved: true, WinningIndex: -1},
		// "open" intentionally absent (not resolved)
	}
	sc := Build("0xtest", trades, res)
	if sc.N != 0 {
		t.Errorf("N = %d, want 0", sc.N)
	}
	if sc.Total.Lots != 0 {
		t.Errorf("lots = %d, want 0 — neither has exited", sc.Total.Lots)
	}
	if sc.SkippedOpen != 1 {
		t.Errorf("skippedOpen = %d, want 1", sc.SkippedOpen)
	}
	if sc.SkippedAmbiguous != 1 {
		t.Errorf("skippedAmbiguous = %d, want 1", sc.SkippedAmbiguous)
	}
}

func TestBuildTrading(t *testing.T) {
	// Bought 100 @ 0.20; sold 40 @ 0.50; held 60 to resolution, which won.
	pos := []Position{{
		ConditionID: "m", OutcomeIndex: 0, Title: "X",
		AvgPrice: 0.20, NetShares: 60, BoughtShares: 100, SoldShares: 40,
		BoughtUSDC: 20, SoldUSDC: 20,
	}}
	res := map[string]polymarket.Resolution{"m": {Resolved: true, WinningIndex: 0}}
	tr := buildTrading(pos, res)

	if !approx(tr.RealizedPnL, 12) { // 20 sold - 40*0.20 cost
		t.Errorf("RealizedPnL = %v, want 12", tr.RealizedPnL)
	}
	if !approx(tr.SettledPnL, 48) { // 60 claim - 60*0.20 cost
		t.Errorf("SettledPnL = %v, want 48", tr.SettledPnL)
	}
	if !approx(tr.TotalPnL, 60) {
		t.Errorf("TotalPnL = %v, want 60", tr.TotalPnL)
	}
	if tr.RoundTrips != 1 || tr.FlipWins != 1 {
		t.Errorf("roundTrips=%d flipWins=%d, want 1/1", tr.RoundTrips, tr.FlipWins)
	}
	if !approx(tr.SoldFraction, 0.4) {
		t.Errorf("SoldFraction = %v, want 0.4", tr.SoldFraction)
	}
	if len(tr.Flips) != 1 || tr.Flips[0].Status != "mixed" {
		t.Fatalf("flips=%d status=%q, want 1/mixed", len(tr.Flips), tr.Flips[0].Status)
	}
}

func TestEdgeStatsScale(t *testing.T) {
	// Zero edge (paid exactly 1.0 for a winner) => fair value => 50.
	fair := Build("0x", []polymarket.Trade{buy("c", 0, 1, 10, 1.0)},
		map[string]polymarket.Resolution{"c": won("c", 0)})
	if fair.ForecasterScore != 50 {
		t.Errorf("zero-edge score = %d, want 50", fair.ForecasterScore)
	}

	build := func(price float64, winning int) Scorecard {
		var trades []polymarket.Trade
		res := map[string]polymarket.Resolution{}
		for i := 0; i < 30; i++ {
			cid := fmt.Sprintf("c%d", i)
			trades = append(trades, buy(cid, 0, int64(i), 100, price))
			res[cid] = won(cid, winning)
		}
		return Build("0x", trades, res)
	}

	if hi := build(0.20, 0); hi.ForecasterScore <= 75 { // cheap winners
		t.Errorf("strong-edge score = %d, want > 75", hi.ForecasterScore)
	}
	if lo := build(0.80, 1); lo.ForecasterScore >= 25 { // dear losers
		t.Errorf("negative-edge score = %d, want < 25", lo.ForecasterScore)
	}
}
