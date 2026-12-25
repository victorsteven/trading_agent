// Package config loads the bot settings from the environment and from an
// optional .env file.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"trading_agent/internal/entities"
)

// Config holds every setting of the bot.
type Config struct {
	Token     string
	AccountID string // empty: use the only account of the token
	Env       string // "practice" or "live"

	Instruments      []string
	Granularity      string // signal timeframe
	TrendGranularity string // trend filter timeframe

	Strategy string // "trend", "meanrev" or "breakout"

	FastEMA     int
	SlowEMA     int
	ATRPeriod   int
	ATRStopMult float64
	RewardRisk  float64

	// Mean reversion and breakout only.
	ChannelPeriod int     // Bollinger band length, or breakout range length
	BandMult      float64 // Bollinger band width in standard deviations
	RSIPeriod     int
	RSILow        float64
	RSIHigh       float64
	ExitPeriod    int // breakout: range length for the exit

	RiskPerTrade      float64 // share of the account risked per trade
	DailyLossLimit    float64 // share of the account lost in one day that stops new trades
	MaxOpenTrades     int
	MaxSpreadFraction float64 // skip the entry when spread > this share of the stop distance

	PollInterval time.Duration
	StateFile    string

	// AI agent only.
	Agents            []string // which agents run together: "claude", "openai"
	AgentModel        string   // the Claude model
	OpenAIModel       string
	OpenAIKey         string
	AgentMaxNewTrades int    // most trades the agent may open in one run
	AgentAllowLive    bool   // the agent refuses a live account unless this is set
	MemoryDB          string // path of the agents' SQLite memory database, empty for none
	DatabaseURL       string // PostgreSQL URL of the agents' memory; when set it is used instead of MemoryDB

	// Daily email report.
	SMTPHost     string
	SMTPPort     int
	SMTPUser     string
	SMTPPassword string
	EmailFrom    string
	EmailTo      []string
}

// Load reads the settings. Real environment variables win over the .env file.
func Load() (Config, error) {
	if err := loadDotEnv(".env"); err != nil {
		return Config{}, err
	}
	var errs []error
	str := func(key, def string) string {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
		return def
	}
	integer := func(key string, def int) int {
		v, err := strconv.Atoi(str(key, strconv.Itoa(def)))
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: not a whole number", key))
		}
		return v
	}
	float := func(key string, def float64) float64 {
		v, err := strconv.ParseFloat(str(key, strconv.FormatFloat(def, 'g', -1, 64)), 64)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: not a number", key))
		}
		return v
	}

	c := Config{
		Token:             str("OANDA_API_TOKEN", ""),
		AccountID:         str("OANDA_ACCOUNT_ID", ""),
		Env:               str("OANDA_ENV", "practice"),
		Granularity:       str("GRANULARITY", "H1"),
		TrendGranularity:  str("TREND_GRANULARITY", "H4"),
		Strategy:          str("STRATEGY", "trend"),
		ChannelPeriod:     integer("CHANNEL_PERIOD", 20),
		BandMult:          float("BAND_MULT", 2),
		RSIPeriod:         integer("RSI_PERIOD", 14),
		RSILow:            float("RSI_LOW", 30),
		RSIHigh:           float("RSI_HIGH", 70),
		ExitPeriod:        integer("EXIT_PERIOD", 10),
		FastEMA:           integer("FAST_EMA", 20),
		SlowEMA:           integer("SLOW_EMA", 50),
		ATRPeriod:         integer("ATR_PERIOD", 14),
		ATRStopMult:       float("ATR_STOP_MULT", 2),
		RewardRisk:        float("REWARD_RISK", 2),
		RiskPerTrade:      float("RISK_PER_TRADE", 0.02),
		DailyLossLimit:    float("DAILY_LOSS_LIMIT", 0.05),
		MaxOpenTrades:     integer("MAX_OPEN_TRADES", 3),
		MaxSpreadFraction: float("MAX_SPREAD_FRACTION", 0.1),
		StateFile:         str("STATE_FILE", ".bot-state.json"),
		AgentModel:        str("AGENT_MODEL", "claude-opus-5-6"),
		OpenAIModel:       str("OPENAI_MODEL", "gpt-6.3-astra"),
		OpenAIKey:         str("OPENAI_API_KEY", ""),
		AgentMaxNewTrades: integer("AGENT_MAX_NEW_TRADES", 2),
		AgentAllowLive:    str("AGENT_ALLOW_LIVE", "false") == "true",
		MemoryDB:          str("MEMORY_DB", ""),
		DatabaseURL:       str("DATABASE_URL", ""),
		SMTPHost:          str("SMTP_HOST", ""),
		SMTPPort:          integer("SMTP_PORT", 587),
		SMTPUser:          str("SMTP_USER", ""),
		SMTPPassword:      str("SMTP_PASSWORD", ""),
		EmailFrom:         str("EMAIL_FROM", ""),
	}
	for name := range strings.SplitSeq(str("INSTRUMENTS", "EUR_USD,GBP_USD,USD_JPY"), ",") {
		if name = strings.ToUpper(strings.TrimSpace(name)); name != "" {
			c.Instruments = append(c.Instruments, name)
		}
	}
	for name := range strings.SplitSeq(str("AGENTS", "claude"), ",") {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" && !slices.Contains(c.Agents, name) {
			c.Agents = append(c.Agents, name)
		}
	}
	for addr := range strings.SplitSeq(str("EMAIL_TO", ""), ",") {
		if addr = strings.TrimSpace(addr); addr != "" {
			c.EmailTo = append(c.EmailTo, addr)
		}
	}
	var err error
	if c.PollInterval, err = time.ParseDuration(str("POLL_INTERVAL", "30s")); err != nil {
		errs = append(errs, errors.New("POLL_INTERVAL: not a duration such as 30s"))
	}

	check := func(ok bool, msg string) {
		if !ok {
			errs = append(errs, errors.New(msg))
		}
	}
	check(c.Token != "", "OANDA_API_TOKEN is not set")
	check(c.Env == "practice" || c.Env == "live", "OANDA_ENV must be practice or live")
	check(c.Strategy == "trend" || c.Strategy == "meanrev" || c.Strategy == "breakout", "STRATEGY must be trend, meanrev or breakout")
	check(c.ChannelPeriod > 1 && c.RSIPeriod > 0 && c.ExitPeriod > 0 && c.BandMult > 0, "CHANNEL_PERIOD, RSI_PERIOD, EXIT_PERIOD and BAND_MULT must be positive")
	check(c.RSILow > 0 && c.RSILow < c.RSIHigh && c.RSIHigh < 100, "RSI_LOW and RSI_HIGH must be between 0 and 100, low below high")
	check(len(c.Instruments) > 0, "INSTRUMENTS is empty")
	check(len(c.Agents) > 0, "AGENTS is empty")
	for _, name := range c.Agents {
		check(name == "claude" || name == "openai", fmt.Sprintf("AGENTS: unknown agent %q; use claude, openai or both", name))
	}
	check(c.FastEMA > 0 && c.FastEMA < c.SlowEMA, "FAST_EMA must be positive and smaller than SLOW_EMA")
	check(c.ATRPeriod > 0 && c.ATRStopMult > 0, "ATR_PERIOD and ATR_STOP_MULT must be positive")
	check(c.RewardRisk >= 0, "REWARD_RISK must not be negative")
	check(c.RiskPerTrade > 0 && c.RiskPerTrade <= 0.05, "RISK_PER_TRADE must be between 0 and 0.05 (5%)")
	check(c.DailyLossLimit > 0 && c.DailyLossLimit < 1, "DAILY_LOSS_LIMIT must be between 0 and 1")
	check(c.MaxOpenTrades > 0, "MAX_OPEN_TRADES must be positive")
	check(c.PollInterval >= time.Second, "POLL_INTERVAL must be at least 1s")
	for _, g := range []string{c.Granularity, c.TrendGranularity} {
		if _, err := entities.Duration(g); err != nil {
			errs = append(errs, err)
		}
	}
	return c, errors.Join(errs...)
}

// loadDotEnv sets the KEY=VALUE lines of a file as environment variables. It
// does not replace variables that are already set. A missing file is fine.
func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(strings.TrimPrefix(key, "export "))
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		if _, set := os.LookupEnv(key); !set {
			os.Setenv(key, value)
		}
	}
	return sc.Err()
}
