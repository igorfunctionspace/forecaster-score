# Forecaster Score

How good is a Polymarket trader *really*? PnL tells you if someone got rich or
lucky. This tells you if they were **right** — how well they read probabilities.

Paste a wallet → it pulls every trade, looks up how those markets actually
resolved, and scores the wallet on proper forecasting metrics.

## What it measures

For every position **held to resolution**, the price the wallet paid is treated
as its implied forecast, scored against the real outcome (1 = won, 0 = lost):

| Metric | Meaning |
|---|---|
| **Accuracy** | win rate across resolved bets |
| **Brier** | mean `(price − outcome)²` — 0 perfect, 0.25 coin-flip. Cheap losses barely hurt; confident-and-wrong is brutal. |
| **Edge / share** | mean `(outcome − price)` — the honest skill number. Positive = outcomes beat the prices paid. |
| **Forecaster Score** | Brier rescaled to 0–100 for a glanceable headline. |
| **PnL** | shown for context only — deliberately *not* the headline. |

Sample size is surfaced (with a **thin-sample** badge under 30 independent
markets) and edge comes with a 95% confidence interval, because a great score
over a handful of bets is noise.

### Why trade history, not the positions snapshot

The Data API `positions` endpoint only returns positions you still hold — when
you win, the position is redeemed and **drops off the list**, so a snapshot is
biased toward losses. This tool reconstructs net positions from the full
`activity` (trade) feed, recovering redeemed winners. (Real example: a test
wallet scored 0/18 on the snapshot but 9/35 on full history.)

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

Pure Go standard library — no external dependencies, single binary.

## Limitations (read these)

- **Edge ≈ price you paid is a censored signal of belief**, not a stated
  forecast: a buy at 30¢ only means "belief > 30%". So this scores the quality
  of the *prices* a wallet trades at, not its private probabilities.
- **Self-selection**: you only measure a wallet on the markets it chose. No
  common question set, so cross-wallet comparison is rough.
- **Correlated bets**: 50 positions on one event ≈ 1 real data point. We count
  distinct events as clusters for the sample gate, but don't fully de-correlate.
- **No market-price benchmark yet**: edge is vs the price paid, not vs the
  market consensus at trade time. That (and per-wallet calibration curves) need
  the price time-series — a planned next step.

Built for fun, but grounded in real proper scoring rules.
