package score

import (
	"fmt"
	"math"
	"testing"

	"forecaster-score/internal/polymarket"
)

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

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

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

func TestBuildMetrics(t *testing.T) {
	positions := []Position{
		// Bought a winner cheap: avg 0.20, won. Great call.
		{ConditionID: "win", OutcomeIndex: 0, NetShares: 100, AvgPrice: 0.20, BoughtUSDC: 20, EventSlug: "e1"},
		// Bought a loser dear: avg 0.80, lost. Bad call.
		{ConditionID: "lose", OutcomeIndex: 1, NetShares: 50, AvgPrice: 0.80, BoughtUSDC: 40, EventSlug: "e2"},
	}
	res := map[string]polymarket.Resolution{
		"win":  {ConditionID: "win", Resolved: true, WinningIndex: 0},
		"lose": {ConditionID: "lose", Resolved: true, WinningIndex: 0}, // held idx 1 => lost
	}
	sc := Build("0xtest", positions, res)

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
	// PnL: win = 100*1 + 0 - 20 = 80 ; lose = 50*0 + 0 - 40 = -40 ; total 40
	if !approx(sc.PnL, 40) {
		t.Errorf("pnl = %v, want 40", sc.PnL)
	}
}

func TestBuildSkipsOpenAmbiguousAndExited(t *testing.T) {
	positions := []Position{
		{ConditionID: "open", OutcomeIndex: 0, NetShares: 100, AvgPrice: 0.5},
		{ConditionID: "amb", OutcomeIndex: 0, NetShares: 100, AvgPrice: 0.5},
		{ConditionID: "exited", OutcomeIndex: 0, NetShares: 0, AvgPrice: 0.5},
	}
	res := map[string]polymarket.Resolution{
		"amb": {ConditionID: "amb", Resolved: true, WinningIndex: -1},
		// "open" intentionally absent (not resolved)
	}
	sc := Build("0xtest", positions, res)
	if sc.N != 0 {
		t.Errorf("N = %d, want 0", sc.N)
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

func TestSkillScore(t *testing.T) {
	res := map[string]polymarket.Resolution{"c": {Resolved: true, WinningIndex: 0}}

	// Zero edge (paid exactly 1.0 for a winner) => fair value => 50.
	fair := Build("0x", []Position{
		{ConditionID: "c", OutcomeIndex: 0, NetShares: 10, AvgPrice: 1.0, BoughtUSDC: 10},
	}, res)
	if fair.ForecasterScore != 50 {
		t.Errorf("zero-edge score = %d, want 50", fair.ForecasterScore)
	}

	// Many cheap winners (big positive edge, decent sample) => well above 50.
	var cheap []Position
	for i := 0; i < 30; i++ {
		cheap = append(cheap, Position{
			ConditionID: "c", OutcomeIndex: 0, NetShares: 100, AvgPrice: 0.20, BoughtUSDC: 20,
		})
	}
	hi := Build("0x", cheap, res)
	if hi.ForecasterScore <= 75 {
		t.Errorf("strong-edge score = %d, want > 75", hi.ForecasterScore)
	}

	// Expensive losers (big negative edge) => well below 50.
	resLose := map[string]polymarket.Resolution{"c": {Resolved: true, WinningIndex: 1}}
	var dear []Position
	for i := 0; i < 30; i++ {
		dear = append(dear, Position{
			ConditionID: "c", OutcomeIndex: 0, NetShares: 100, AvgPrice: 0.80, BoughtUSDC: 80,
		})
	}
	lo := Build("0x", dear, resLose)
	if lo.ForecasterScore >= 25 {
		t.Errorf("negative-edge score = %d, want < 25", lo.ForecasterScore)
	}
}
