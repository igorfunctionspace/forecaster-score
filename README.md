# Forecaster Score

How good is a Polymarket trader *really*? PnL tells you if someone got rich or
lucky. This tells you if they were **right** — how well they read probabilities.

Paste a wallet → it pulls every trade, looks up how those markets actually
resolved, and scores the wallet on proper forecasting metrics.

## The idea: every share has an exit

The price you pay for an outcome token is your implied forecast. The trick is
what you score it *against*. This tool's answer:

> **Every share you buy eventually exits. A resolution is just a forced sale at
> 100¢ or 0¢.**

So one rule covers everything a wallet does:

```
edge per share = exit price − entry price
  sold early           → exit = the price you sold at
  held to resolution   → exit = 1.00 (won) or 0.00 (lost)
```

Both are measured in the same unit — cents of mispricing captured per share —
so they add up. The headline splits into the two ways edge is earned:

| Component | Question it answers | Built from |
|---|---|---|
| **Total edge** | the headline Forecaster Score | every exit |
| **Outcome edge** | did you beat the *world*? | shares held to settlement |
| **Market edge** | did you beat the *price*? | shares sold before settlement |

**50 = you priced things fairly. Above = genuine foresight. Below = overpaying.**

Edge is weighted by `√capital`, so bigger bets count more without one bet
dominating, then shrunk toward 50 by Kish's *effective* sample size — three big
parcels and forty specks of dust count as a handful, not forty-three.

### Why not just score what was held to resolution?

That was the original design, and it was wrong in two ways.

**It let a wallet grade its own homework.** Buy at 30¢, watch it slide to 10¢,
sell — that forecast never gets marked. Buy at 30¢, ride it to settlement, win —
scored +0.70. Cutting losers early *inflated* the score, and conviction holders
were punished relative to identical-skill traders who trimmed. Survivorship bias
sitting in the headline number.

**And selling early is still forecasting.** Buy at 16¢, sell at 58¢ and you
found a mispricing the market later agreed with. Under the old rule that was
worth exactly zero.

A wallet can now come out as *"sharp tape, wrong world"* — positive market edge,
negative outcome edge — which is a real and common way to be good at this. The
verdict reads the two components as a quadrant rather than thresholding one
number.

### Vindication rate

Counting sales as skill needs a counterweight, so: of the parcels you sold in
markets that have since settled, how often did the side you held go on to win?
Sell at 95¢ into something that resolves NO and you keep the money — but not the
credit. Market edge says you beat the price; this says whether you also beat the
outcome.

## The rest of the report

Alongside the score, a second view asks a different question — *were your
beliefs true?* — over **every token bought in a market that has settled**,
including ones sold long before it did:

| Metric | Meaning |
|---|---|
| **Accuracy** | win rate; intuitive but blind to the price paid |
| **Brier** | mean `(price − outcome)²` — 0 perfect, 0.25 coin-flip. Context only, *not* the score's basis. |
| **Mean edge** | mean `(outcome − price)`, one token one vote, with a 95% CI |
| **Calibration** | realised win-rate vs price paid, by price band |
| **By conviction / by subject** | where the edge actually lives |

Then a trading lens: realised vs settled P&L, flip win-rate, paper-hands index,
a behavioural archetype, and a full per-token ledger.

Sample size is surfaced throughout, with a **thin-sample** badge under 30
independent markets, because a great score over a handful of bets is noise.

### Why trade history, not the positions snapshot

The Data API `positions` endpoint only returns positions you still hold — when
you win, the position is redeemed and **drops off the list**, so a snapshot is
biased toward losses. This tool reconstructs positions from the full `activity`
(trade) feed, recovering redeemed winners. (Real example: a test wallet scored
0/18 on the snapshot but 9/35 on full history.)

Buys are matched to exits **FIFO**, so buy-sell-rebuy reads as two distinct
forecasts rather than one smeared entry price. Total P&L is identical either
way — FIFO only changes attribution — which the test suite pins as an invariant
against the independently-computed trading view.

## Data sources

Both are free, public, no auth:
- **Data API** (`data-api.polymarket.com/activity`) — wallet trade history.
- **Gamma API** (`gamma-api.polymarket.com/markets`) — market resolutions.

Resolved markets are immutable, so resolutions are cached in-memory and shared
across lookups to keep API calls minimal.

## Run

```sh
go build -o forecaster-score .

# Web UI (HTMX) on http://localhost:8080
./forecaster-score

# Or score a wallet straight from the CLI
./forecaster-score -wallet 0xYOURWALLET
```

Pure Go standard library — no external dependencies, single binary. If your
DNS resolver is flaky, `GODEBUG=netdns=cgo` helps.

Two pages: `/` is a share-card score reveal, `/report` is the full statistics
paper with the working shown.

## Limitations (read these)

- **Price paid is a censored signal of belief**, not a stated forecast: a buy at
  30¢ only means "belief > 30%". So this scores the quality of the *prices* a
  wallet trades at, not its private probabilities.
- **Self-selection**: you only measure a wallet on the markets it chose. No
  common question set, so cross-wallet comparison is rough.
- **Correlated bets**: 50 positions on one event ≈ 1 real data point. Distinct
  events are counted as clusters for the sample gate, but the confidence
  intervals still treat parcels as independent, so they read narrower than they
  should.
- **Scalping scores mildly, by design**: resolution exits swing ±100¢ while
  sales usually swing ±10¢, so a market maker capturing a cent a trade lands
  near 52 — positive, never heroic. Holding to settlement is the bigger claim
  and moves the score more.
- **Open positions are excluded** — the wallet can still be proven wrong.
- **No market-price benchmark yet**: edge is vs the price *you* paid, not vs the
  market consensus at trade time. That (and per-wallet calibration curves) need
  the price time-series — a planned next step.

Built for fun, but grounded in real proper scoring rules.
