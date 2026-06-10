// Package polymarket provides minimal clients for the two free, public
// Polymarket APIs we need: the Data API (a wallet's trade history) and the
// Gamma API (market resolutions). No auth, no keys.
package polymarket

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	dataAPI  = "https://data-api.polymarket.com"
	gammaAPI = "https://gamma-api.polymarket.com"
)

// Trade is a single fill from a wallet's on-chain activity.
type Trade struct {
	ConditionID  string
	OutcomeIndex int
	Outcome      string  // "Yes" / "No"
	Side         string  // "BUY" / "SELL"
	Price        float64 // price paid per share, 0..1
	Shares       float64
	USDC         float64
	Timestamp    int64
	Title        string
	EventSlug    string
}

// Resolution is a market's settled outcome from Gamma.
type Resolution struct {
	ConditionID  string
	Resolved     bool
	WinningIndex int // index whose outcomePrice == 1; -1 if ambiguous (e.g. 50/50)
	Question     string
}

// Client talks to the Polymarket APIs.
type Client struct {
	HTTP *http.Client
}

func New() *Client {
	return &Client{HTTP: &http.Client{Timeout: 30 * time.Second}}
}

// get fetches a URL, retrying transient failures (flaky DNS/network, 429, 5xx)
// with quadratic backoff. Permanent failures (4xx) return immediately.
func (c *Client) get(rawURL string) ([]byte, error) {
	const attempts = 4
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			time.Sleep(time.Duration(i*i) * 300 * time.Millisecond)
		}
		body, retryable, err := c.doGet(rawURL)
		if err == nil {
			return body, nil
		}
		lastErr = err
		if !retryable {
			return nil, err
		}
	}
	return nil, lastErr
}

func (c *Client) doGet(rawURL string) (body []byte, retryable bool, err error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, false, err
	}
	// The Data/Gamma APIs 403 requests without a browser-like User-Agent.
	req.Header.Set("User-Agent", "forecaster-score/1.0 (+https://github.com)")
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, true, err // network/DNS error — worth a retry
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		return nil, true, err
	}
	if resp.StatusCode != http.StatusOK {
		retry := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return nil, retry, fmt.Errorf("GET %s: status %d: %s", rawURL, resp.StatusCode, snippet(body))
	}
	return body, false, nil
}

func snippet(b []byte) string {
	if len(b) > 200 {
		return string(b[:200])
	}
	return string(b)
}

// --- Data API: trade history ---

type activityRow struct {
	ConditionID  string  `json:"conditionId"`
	Type         string  `json:"type"`
	Size         float64 `json:"size"`
	USDCSize     float64 `json:"usdcSize"`
	Price        float64 `json:"price"`
	Side         string  `json:"side"`
	OutcomeIndex int     `json:"outcomeIndex"`
	Title        string  `json:"title"`
	EventSlug    string  `json:"eventSlug"`
	Outcome      string  `json:"outcome"`
	Timestamp    int64   `json:"timestamp"`
	TxHash       string  `json:"transactionHash"`
}

const (
	// maxOffset is the Data API's hard cap on the activity offset param. We page
	// up to it within one time window, then move the window with the `end` param.
	maxOffset = 3000
	// maxWindows bounds the time-walk: ~maxWindows * 3500 fills before we stop and
	// flag truncated. 12 ≈ 42k fills — full history for any human trader; only
	// high-frequency bots hit the cap (and get marked "approximate").
	maxWindows = 12
)

// Trades returns TRADE fills for a wallet. Offset is capped at 3000 by the API,
// so to fetch full history we page within a window, then walk the window
// backwards in time using the `end` timestamp filter. truncated is true only in
// pathological cases (more than maxWindows of history, or a single timestamp
// with more fills than the offset cap).
func (c *Client) Trades(wallet string) (trades []Trade, truncated bool, err error) {
	const page = 500
	seen := make(map[string]struct{}) // dedupe boundary-overlap between windows
	var end int64                     // 0 = newest; otherwise upper bound (inclusive) on timestamp

	for window := 0; window < maxWindows; window++ {
		var minTS int64 = math.MaxInt64
		newRows, capped := 0, false

		for offset := 0; ; offset += page {
			u := fmt.Sprintf("%s/activity?user=%s&limit=%d&offset=%d&type=TRADE",
				dataAPI, url.QueryEscape(wallet), page, offset)
			if end > 0 {
				u += fmt.Sprintf("&end=%d", end)
			}
			body, err := c.get(u)
			if err != nil {
				return nil, false, err
			}
			var rows []activityRow
			if err := json.Unmarshal(body, &rows); err != nil {
				return nil, false, fmt.Errorf("decode activity: %w", err)
			}
			for _, r := range rows {
				if r.Timestamp < minTS {
					minTS = r.Timestamp
				}
				if r.Type != "TRADE" || r.ConditionID == "" {
					continue
				}
				key := fmt.Sprintf("%s|%d|%s|%g|%g", r.TxHash, r.OutcomeIndex, r.Side, r.Price, r.Size)
				if _, dup := seen[key]; dup {
					continue
				}
				seen[key] = struct{}{}
				newRows++
				trades = append(trades, Trade{
					ConditionID:  r.ConditionID,
					OutcomeIndex: r.OutcomeIndex,
					Outcome:      r.Outcome,
					Side:         strings.ToUpper(r.Side),
					Price:        r.Price,
					Shares:       r.Size,
					USDC:         r.USDCSize,
					Timestamp:    r.Timestamp,
					Title:        r.Title,
					EventSlug:    r.EventSlug,
				})
			}
			if len(rows) < page {
				break // reached the oldest row in this window
			}
			if offset+page > maxOffset {
				capped = true // window has more than the offset cap; move the window
				break
			}
		}

		if !capped {
			return trades, false, nil // fetched a full window to its end => done
		}
		if newRows == 0 || minTS >= end && end > 0 {
			// No progress: a single timestamp holds more fills than the cap can reach.
			return trades, true, nil
		}
		end = minTS // walk older; boundary rows dedupe via seen
	}
	return trades, true, nil // hit maxWindows
}

// --- Gamma API: resolutions ---

type gammaMarket struct {
	ConditionID   string `json:"conditionId"`
	Closed        bool   `json:"closed"`
	UMA           string `json:"umaResolutionStatus"`
	OutcomePrices string `json:"outcomePrices"` // JSON-encoded string, e.g. `["0","1"]`
	Question      string `json:"question"`
}

// Resolutions fetches settlement outcomes for the given condition IDs. Markets
// that are not yet resolved are simply absent from the returned map.
func (c *Client) Resolutions(conditionIDs []string) (map[string]Resolution, error) {
	out := make(map[string]Resolution)
	const chunk = 20 // keep query strings short
	for i := 0; i < len(conditionIDs); i += chunk {
		end := min(i+chunk, len(conditionIDs))
		ids := conditionIDs[i:end]
		// closed=true restricts to resolved markets, which is exactly our filter.
		// Gamma expects condition_ids as repeated params, not comma-separated.
		q := url.Values{}
		q.Set("closed", "true")
		q.Set("limit", strconv.Itoa(chunk))
		for _, id := range ids {
			q.Add("condition_ids", id)
		}
		body, err := c.get(gammaAPI + "/markets?" + q.Encode())
		if err != nil {
			return nil, err
		}
		var markets []gammaMarket
		if err := json.Unmarshal(body, &markets); err != nil {
			return nil, fmt.Errorf("decode gamma: %w", err)
		}
		for _, m := range markets {
			if !m.Closed {
				continue
			}
			out[m.ConditionID] = Resolution{
				ConditionID:  m.ConditionID,
				Resolved:     true,
				WinningIndex: winningIndex(m.OutcomePrices),
				Question:     m.Question,
			}
		}
	}
	return out, nil
}

// winningIndex parses Gamma's JSON-string price array and returns the index
// that settled to 1. Returns -1 for ambiguous resolutions (no clear winner).
func winningIndex(pricesJSON string) int {
	var prices []string
	if err := json.Unmarshal([]byte(pricesJSON), &prices); err != nil {
		return -1
	}
	win := -1
	for i, p := range prices {
		v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return -1
		}
		if v > 0.99 {
			if win != -1 {
				return -1 // more than one "winner" => ambiguous
			}
			win = i
		}
	}
	return win
}
