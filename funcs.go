package main

import (
	"fmt"
	"html/template"
	"math"
)

// funcMap holds the formatting helpers used by the HTML templates.
var funcMap = template.FuncMap{
	"pct":    func(f float64) string { return fmt.Sprintf("%.0f%%", f*100) },
	"pw":     func(f float64) string { return fmt.Sprintf("%.1f", f*100) }, // 0..1 -> percent for CSS width/left
	"f4":     func(f float64) string { return fmt.Sprintf("%.4f", f) },
	"f1":     func(f float64) string { return fmt.Sprintf("%.1f", f) },
	"signed": func(f float64) string { return fmt.Sprintf("%+.3f", f) },
	"signclass": func(f float64) string {
		switch {
		case f > 0:
			return "pos"
		case f < 0:
			return "neg"
		default:
			return "mut"
		}
	},
	"money": func(f float64) string {
		if f < 0 {
			return fmt.Sprintf("-$%.2f", math.Abs(f))
		}
		return fmt.Sprintf("$%.2f", f)
	},
	"archetype": func(soldFraction float64) string { // trading personality from paper-hands index
		switch {
		case soldFraction < 0.15:
			return "DIAMOND HANDS"
		case soldFraction > 0.55:
			return "FLIPPER"
		default:
			return "SWING TRADER"
		}
	},
	"short": func(s string) string { // 0x0aba…7202A
		if len(s) >= 12 {
			return s[:6] + "…" + s[len(s)-4:]
		}
		return s
	},
	"tier": func(s int) string { // score-tier nickname — placeholders, to wordsmith
		switch {
		case s >= 85:
			return "ORACLE"
		case s >= 70:
			return "SMART MONEY"
		case s >= 55:
			return "EDGED"
		case s >= 45:
			return "COIN FLIP"
		case s >= 30:
			return "VIBES-BASED"
		case s >= 16:
			return "OVERPAYER"
		case s >= 1:
			return "EXIT LIQUIDITY"
		default:
			return "WHY ARE YOU DOING THIS?"
		}
	},
	// ── degen meme mode (placeholders, to wordsmith) ──
	"memeTier": func(s int) string {
		switch {
		case s >= 85:
			return "GIGACHAD"
		case s >= 70:
			return "CHAD"
		case s >= 55:
			return "COOKING"
		case s >= 45:
			return "NPC"
		case s >= 30:
			return "SMALL PP"
		case s >= 16:
			return "EXIT LIQUIDITY"
		case s >= 1:
			return "LIQUIDATED"
		default:
			return "WHY ARE YOU DOING THIS"
		}
	},
	"personaEmoji": func(p string) string {
		switch p {
		case "Market Maker":
			return "🏦"
		case "Arbitrageur":
			return "🐀"
		case "Whale":
			return "🐳"
		case "Longshot Merchant":
			return "🎰"
		case "Favourite Masher":
			return "🧊"
		case "Paper Hands":
			return "🧻"
		case "Diamond Hands":
			return "💎"
		case "Tourist":
			return "🧭"
		default:
			return "🎲"
		}
	},
	"personaName": func(p string) string {
		switch p {
		case "Market Maker":
			return "THE HOUSE"
		case "Arbitrageur":
			return "RISK-FREE RAT"
		case "Whale":
			return "WHALE"
		case "Longshot Merchant":
			return "SCRATCHCARD DEGEN"
		case "Favourite Masher":
			return "CHALK EATER"
		case "Paper Hands":
			return "PAPER HANDS"
		case "Diamond Hands":
			return "DIAMOND HANDS"
		case "Tourist":
			return "NORMIE"
		default:
			return "DEGEN"
		}
	},
	"sharesfmt": func(f float64) string {
		if f >= 1000 {
			return fmt.Sprintf("%.1fk", f/1000)
		}
		return fmt.Sprintf("%.0f", f)
	},
	"cents": func(f float64) string {
		c := f * 100
		if c < 10 {
			return fmt.Sprintf("%.1f¢", c)
		}
		return fmt.Sprintf("%.0f¢", c)
	},
}
