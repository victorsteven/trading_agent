// Package oanda is the adapter for the broker: a small client for the OANDA
// v20 REST API that returns the domain types of internal/entities.
// API reference: https://developer.oanda.com/rest-live-v20/introduction/
package oanda

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"trading_agent/internal/entities"
)

const (
	practiceURL = "https://api-fxpractice.oanda.com"
	liveURL     = "https://api-fxtrade.oanda.com"

	// MaxCandles is the most candles the API returns in one request.
	MaxCandles = 5000
)

// Client calls the OANDA v20 REST API.
type Client struct {
	base      string
	token     string
	http      *http.Client
	retryWait time.Duration
}

// New returns a client for the "practice" or "live" environment.
func New(env, token string) (*Client, error) {
	switch env {
	case "practice":
		return NewWithBaseURL(practiceURL, token), nil
	case "live":
		return NewWithBaseURL(liveURL, token), nil
	}
	return nil, fmt.Errorf("unknown environment %q (use practice or live)", env)
}

// NewWithBaseURL returns a client for a custom server. Tests use it.
func NewWithBaseURL(base, token string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), token: token, http: &http.Client{Timeout: 20 * time.Second}, retryWait: time.Second}
}

// APIError is an error response from OANDA.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("oanda: HTTP %d: %s", e.Status, e.Message)
}

// num reads a decimal that OANDA sends as a JSON string.
type num float64

func (n *num) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*n = 0
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("oanda: bad number %s", b)
	}
	*n = num(f)
	return nil
}

// do sends one request. A read (GET) is tried up to four times, because the
// OANDA servers sometimes answer a good request with a short-lived 401, 429
// or 5xx. An order is never sent twice.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	attempts := 1
	if method == http.MethodGet {
		attempts = 4
	}
	var err error
	for try := range attempts {
		if try > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(try) * c.retryWait):
			}
		}
		if err = c.once(ctx, method, path, query, body, out); err == nil || !retriable(err) {
			return err
		}
	}
	return err
}

func retriable(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status == 401 || apiErr.Status == 429 || apiErr.Status >= 500
	}
	return true // network error
}

func (c *Client) once(ctx context.Context, method, path string, query url.Values, body, out any) error {
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept-Datetime-Format", "RFC3339")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var e struct {
			ErrorMessage string `json:"errorMessage"`
			Reject       struct {
				Reason string `json:"rejectReason"`
			} `json:"orderRejectTransaction"`
		}
		_ = json.Unmarshal(data, &e)
		msg := e.ErrorMessage
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		if e.Reject.Reason != "" {
			msg += " (" + e.Reject.Reason + ")"
		}
		return &APIError{Status: resp.StatusCode, Message: msg}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// AccountIDs lists the accounts the token can use.
func (c *Client) AccountIDs(ctx context.Context) ([]string, error) {
	var r struct {
		Accounts []struct {
			ID string `json:"id"`
		} `json:"accounts"`
	}
	if err := c.do(ctx, http.MethodGet, "/v3/accounts", nil, nil, &r); err != nil {
		return nil, err
	}
	ids := make([]string, len(r.Accounts))
	for i, a := range r.Accounts {
		ids[i] = a.ID
	}
	return ids, nil
}

// Summary returns the current state of an account.
func (c *Client) Summary(ctx context.Context, accountID string) (entities.Account, error) {
	var r struct {
		Account struct {
			ID              string `json:"id"`
			Currency        string `json:"currency"`
			Balance         num    `json:"balance"`
			NAV             num    `json:"NAV"`
			UnrealizedPL    num    `json:"unrealizedPL"`
			MarginAvailable num    `json:"marginAvailable"`
			OpenTradeCount  int    `json:"openTradeCount"`
		} `json:"account"`
	}
	if err := c.do(ctx, http.MethodGet, "/v3/accounts/"+accountID+"/summary", nil, nil, &r); err != nil {
		return entities.Account{}, err
	}
	a := r.Account
	return entities.Account{
		ID: a.ID, Currency: a.Currency, Balance: float64(a.Balance), NAV: float64(a.NAV),
		UnrealizedPL: float64(a.UnrealizedPL), MarginAvailable: float64(a.MarginAvailable), OpenTradeCount: a.OpenTradeCount,
	}, nil
}

// Instruments returns the specification of the named instruments.
func (c *Client) Instruments(ctx context.Context, accountID string, names []string) (map[string]entities.Instrument, error) {
	var r struct {
		Instruments []struct {
			Name                string `json:"name"`
			DisplayPrecision    int    `json:"displayPrecision"`
			PipLocation         int    `json:"pipLocation"`
			TradeUnitsPrecision int    `json:"tradeUnitsPrecision"`
			MinimumTradeSize    num    `json:"minimumTradeSize"`
			MarginRate          num    `json:"marginRate"`
		} `json:"instruments"`
	}
	q := url.Values{"instruments": {strings.Join(names, ",")}}
	if err := c.do(ctx, http.MethodGet, "/v3/accounts/"+accountID+"/instruments", q, nil, &r); err != nil {
		return nil, err
	}
	out := make(map[string]entities.Instrument, len(r.Instruments))
	for _, i := range r.Instruments {
		out[i.Name] = entities.Instrument{
			Name: i.Name, PricePrecision: i.DisplayPrecision, PipLocation: i.PipLocation,
			UnitsPrecision: i.TradeUnitsPrecision, MinUnits: float64(i.MinimumTradeSize), MarginRate: float64(i.MarginRate),
		}
	}
	return out, nil
}

type candlesResponse struct {
	Candles []struct {
		Complete bool      `json:"complete"`
		Volume   int       `json:"volume"`
		Time     time.Time `json:"time"`
		Mid      struct {
			O num `json:"o"`
			H num `json:"h"`
			L num `json:"l"`
			C num `json:"c"`
		} `json:"mid"`
	} `json:"candles"`
}

func (c *Client) candles(ctx context.Context, instrument string, q url.Values) ([]entities.Candle, error) {
	q.Set("price", "M")
	var r candlesResponse
	if err := c.do(ctx, http.MethodGet, "/v3/instruments/"+instrument+"/candles", q, nil, &r); err != nil {
		return nil, err
	}
	out := make([]entities.Candle, len(r.Candles))
	for i, k := range r.Candles {
		out[i] = entities.Candle{
			Time: k.Time, Open: float64(k.Mid.O), High: float64(k.Mid.H), Low: float64(k.Mid.L),
			Close: float64(k.Mid.C), Volume: k.Volume, Complete: k.Complete,
		}
	}
	return out, nil
}

// Candles returns the latest count mid-price candles, oldest first. The last
// one is usually still forming (Complete is false).
func (c *Client) Candles(ctx context.Context, instrument, granularity string, count int) ([]entities.Candle, error) {
	return c.candles(ctx, instrument, url.Values{
		"granularity": {granularity},
		"count":       {strconv.Itoa(min(count, MaxCandles))},
	})
}

// History returns all completed candles with a start time in [from, to).
func (c *Client) History(ctx context.Context, instrument, granularity string, from, to time.Time) ([]entities.Candle, error) {
	var out []entities.Candle
	for from.Before(to) {
		batch, err := c.candles(ctx, instrument, url.Values{
			"granularity": {granularity},
			"count":       {strconv.Itoa(MaxCandles)},
			"from":        {from.UTC().Format(time.RFC3339)},
		})
		if err != nil {
			return nil, err
		}
		added := false
		for _, k := range batch {
			if !k.Complete || !k.Time.Before(to) {
				return out, nil
			}
			if len(out) > 0 && !k.Time.After(out[len(out)-1].Time) {
				continue
			}
			out = append(out, k)
			added = true
		}
		if !added {
			break
		}
		from = out[len(out)-1].Time.Add(time.Second)
	}
	return out, nil
}

// Pricing returns the current quotes of the named instruments.
func (c *Client) Pricing(ctx context.Context, accountID string, instruments []string) (map[string]entities.Price, error) {
	type level struct {
		Price num `json:"price"`
	}
	var r struct {
		Prices []struct {
			Instrument  string  `json:"instrument"`
			Tradeable   bool    `json:"tradeable"`
			Bids        []level `json:"bids"`
			Asks        []level `json:"asks"`
			CloseoutBid num     `json:"closeoutBid"`
			CloseoutAsk num     `json:"closeoutAsk"`
			// Older response field, kept as a fallback.
			Factors *struct {
				Positive num `json:"positiveUnits"`
				Negative num `json:"negativeUnits"`
			} `json:"quoteHomeConversionFactors"`
		} `json:"prices"`
		HomeConversions []struct {
			Currency    string `json:"currency"`
			AccountGain num    `json:"accountGain"`
			AccountLoss num    `json:"accountLoss"`
		} `json:"homeConversions"`
	}
	q := url.Values{
		"instruments":            {strings.Join(instruments, ",")},
		"includeHomeConversions": {"true"},
	}
	if err := c.do(ctx, http.MethodGet, "/v3/accounts/"+accountID+"/pricing", q, nil, &r); err != nil {
		return nil, err
	}
	conv := map[string]float64{}
	for _, h := range r.HomeConversions {
		conv[h.Currency] = float64(h.AccountGain+h.AccountLoss) / 2
	}
	out := make(map[string]entities.Price, len(r.Prices))
	for _, p := range r.Prices {
		price := entities.Price{
			Instrument: p.Instrument, Tradeable: p.Tradeable,
			Bid: float64(p.CloseoutBid), Ask: float64(p.CloseoutAsk),
			QuoteToHome: conv[entities.QuoteCurrency(p.Instrument)],
		}
		if len(p.Bids) > 0 {
			price.Bid = float64(p.Bids[0].Price)
		}
		if len(p.Asks) > 0 {
			price.Ask = float64(p.Asks[0].Price)
		}
		if price.QuoteToHome == 0 && p.Factors != nil {
			price.QuoteToHome = float64(p.Factors.Positive+p.Factors.Negative) / 2
		}
		out[p.Instrument] = price
	}
	return out, nil
}

// QuoteToHome returns the value, in the account's home currency, of one unit
// of the quote currency of p.
func (c *Client) QuoteToHome(ctx context.Context, accountID, home string, p entities.Price) (float64, error) {
	quote := entities.QuoteCurrency(p.Instrument)
	if quote == home {
		return 1, nil
	}
	if p.QuoteToHome > 0 {
		return p.QuoteToHome, nil
	}
	// OANDA sent no conversion rate: read it from the currency pair itself.
	direct, inverse := quote+"_"+home, home+"_"+quote
	if prices, err := c.Pricing(ctx, accountID, []string{direct}); err == nil {
		if q := prices[direct]; q.Bid > 0 && q.Ask > 0 {
			return (q.Bid + q.Ask) / 2, nil
		}
	}
	if prices, err := c.Pricing(ctx, accountID, []string{inverse}); err == nil {
		if q := prices[inverse]; q.Bid > 0 && q.Ask > 0 {
			return 2 / (q.Bid + q.Ask), nil
		}
	}
	return 0, fmt.Errorf("no conversion rate from %s to %s", quote, home)
}

type tradesResponse struct {
	Trades []struct {
		ID                string    `json:"id"`
		Instrument        string    `json:"instrument"`
		InitialUnits      num       `json:"initialUnits"`
		CurrentUnits      num       `json:"currentUnits"`
		Price             num       `json:"price"`
		UnrealizedPL      num       `json:"unrealizedPL"`
		RealizedPL        num       `json:"realizedPL"`
		AverageClosePrice num       `json:"averageClosePrice"`
		OpenTime          time.Time `json:"openTime"`
		CloseTime         time.Time `json:"closeTime"`
		StopLossOrder     *struct {
			Price num `json:"price"`
		} `json:"stopLossOrder"`
		TakeProfitOrder *struct {
			Price num `json:"price"`
		} `json:"takeProfitOrder"`
		ClientExtensions *struct {
			Tag string `json:"tag"`
		} `json:"clientExtensions"`
	} `json:"trades"`
}

func (r tradesResponse) trades() []entities.Trade {
	out := make([]entities.Trade, len(r.Trades))
	for i, t := range r.Trades {
		out[i] = entities.Trade{
			ID: t.ID, Instrument: t.Instrument, Units: float64(t.CurrentUnits),
			Price: float64(t.Price), UnrealizedPL: float64(t.UnrealizedPL), OpenTime: t.OpenTime,
			RealizedPL: float64(t.RealizedPL), ClosePrice: float64(t.AverageClosePrice), CloseTime: t.CloseTime,
		}
		if out[i].Units == 0 {
			out[i].Units = float64(t.InitialUnits)
		}
		if t.StopLossOrder != nil {
			out[i].StopLoss = float64(t.StopLossOrder.Price)
		}
		if t.TakeProfitOrder != nil {
			out[i].TakeProfit = float64(t.TakeProfitOrder.Price)
		}
		if t.ClientExtensions != nil {
			out[i].Tag = t.ClientExtensions.Tag
		}
	}
	return out
}

// OpenTrades returns all open trades of the account.
func (c *Client) OpenTrades(ctx context.Context, accountID string) ([]entities.Trade, error) {
	var r tradesResponse
	if err := c.do(ctx, http.MethodGet, "/v3/accounts/"+accountID+"/openTrades", nil, nil, &r); err != nil {
		return nil, err
	}
	return r.trades(), nil
}

// ClosedTrades returns the most recently opened closed trades, newest first.
func (c *Client) ClosedTrades(ctx context.Context, accountID string, count int) ([]entities.Trade, error) {
	var r tradesResponse
	q := url.Values{"state": {"CLOSED"}, "count": {strconv.Itoa(count)}}
	if err := c.do(ctx, http.MethodGet, "/v3/accounts/"+accountID+"/trades", q, nil, &r); err != nil {
		return nil, err
	}
	return r.trades(), nil
}

// SetStopLoss replaces the stop-loss order of an open trade.
func (c *Client) SetStopLoss(ctx context.Context, accountID, tradeID string, price float64, pricePrecision int) error {
	body := map[string]any{"stopLoss": map[string]string{
		"price": strconv.FormatFloat(price, 'f', pricePrecision, 64), "timeInForce": "GTC",
	}}
	return c.do(ctx, http.MethodPut, "/v3/accounts/"+accountID+"/trades/"+tradeID+"/orders", nil, body, nil)
}

type fillResponse struct {
	Fill *struct {
		Price       num `json:"price"`
		Units       num `json:"units"`
		PL          num `json:"pl"`
		TradeOpened struct {
			TradeID string `json:"tradeID"`
		} `json:"tradeOpened"`
	} `json:"orderFillTransaction"`
	Cancel *struct {
		Reason string `json:"reason"`
	} `json:"orderCancelTransaction"`
}

func (r fillResponse) result() (entities.Fill, error) {
	if r.Fill == nil {
		reason := "no fill reported"
		if r.Cancel != nil {
			reason = r.Cancel.Reason
		}
		return entities.Fill{}, fmt.Errorf("oanda: order not filled: %s", reason)
	}
	return entities.Fill{
		TradeID: r.Fill.TradeOpened.TradeID, Price: float64(r.Fill.Price),
		Units: float64(r.Fill.Units), PL: float64(r.Fill.PL),
	}, nil
}

// MarketOrder places a fill-or-kill market order. OANDA creates the stop-loss
// and the take-profit in the same step as the fill, so the trade is never
// open without a stop.
func (c *Client) MarketOrder(ctx context.Context, accountID string, o entities.OrderRequest) (entities.Fill, error) {
	if o.StopLoss <= 0 {
		return entities.Fill{}, fmt.Errorf("oanda: refusing to place an order without a stop-loss")
	}
	price := func(p float64) map[string]string {
		return map[string]string{"price": strconv.FormatFloat(p, 'f', o.PricePrecision, 64), "timeInForce": "GTC"}
	}
	order := map[string]any{
		"type":           "MARKET",
		"instrument":     o.Instrument,
		"units":          strconv.FormatFloat(o.Units, 'f', o.UnitsPrecision, 64),
		"timeInForce":    "FOK",
		"positionFill":   "DEFAULT",
		"stopLossOnFill": price(o.StopLoss),
	}
	if o.TakeProfit > 0 {
		order["takeProfitOnFill"] = price(o.TakeProfit)
	}
	if o.Tag != "" {
		order["tradeClientExtensions"] = map[string]string{"tag": o.Tag}
	}
	var r fillResponse
	if err := c.do(ctx, http.MethodPost, "/v3/accounts/"+accountID+"/orders", nil, map[string]any{"order": order}, &r); err != nil {
		return entities.Fill{}, err
	}
	return r.result()
}

// CloseTrade closes an open trade completely.
func (c *Client) CloseTrade(ctx context.Context, accountID, tradeID string) (entities.Fill, error) {
	var r fillResponse
	path := "/v3/accounts/" + accountID + "/trades/" + tradeID + "/close"
	if err := c.do(ctx, http.MethodPut, path, nil, map[string]string{"units": "ALL"}, &r); err != nil {
		return entities.Fill{}, err
	}
	return r.result()
}
