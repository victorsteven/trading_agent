package entities

import (
	"strings"
	"time"
)

// Account is the state of one trading account.
type Account struct {
	ID              string
	Currency        string // home currency
	Balance         float64
	NAV             float64 // balance plus unrealized profit and loss
	UnrealizedPL    float64
	MarginAvailable float64
	OpenTradeCount  int
}

// Instrument is the trading specification of one instrument.
type Instrument struct {
	Name           string
	PricePrecision int     // decimal places in a price
	PipLocation    int     // -4 means one pip is 0.0001
	UnitsPrecision int     // decimal places in a unit count
	MinUnits       float64 // smallest order size
	MarginRate     float64
}

// Price is the current quote of one instrument.
type Price struct {
	Instrument string
	Bid        float64
	Ask        float64
	Tradeable  bool
	// QuoteToHome is the home-currency value of one unit of the quote
	// currency. It is 0 when OANDA did not send a conversion rate.
	QuoteToHome float64
}

// Trade is an open or a closed trade.
type Trade struct {
	ID           string
	Instrument   string
	Units        float64 // positive for long, negative for short; for a closed trade the size it was opened with
	Price        float64 // entry price
	UnrealizedPL float64
	StopLoss     float64 // 0 when the trade has no stop-loss order
	TakeProfit   float64 // 0 when the trade has no take-profit order
	OpenTime     time.Time
	Tag          string // the label given when the trade was opened, "" for none

	// Closed trades only.
	RealizedPL float64
	ClosePrice float64
	CloseTime  time.Time
}

// OrderRequest is a market order with a stop-loss attached.
type OrderRequest struct {
	Instrument     string
	Units          float64 // positive to buy, negative to sell
	StopLoss       float64 // price, required
	TakeProfit     float64 // price, 0 for none
	Tag            string  // optional label stored on the trade, to tell who opened it
	UnitsPrecision int
	PricePrecision int
}

// Fill is the result of a filled order.
type Fill struct {
	TradeID string
	Price   float64
	Units   float64
	PL      float64 // realized profit or loss, set when a trade was closed
}

// QuoteCurrency returns the quote currency of an instrument name such as
// "EUR_USD".
func QuoteCurrency(instrument string) string {
	_, quote, _ := strings.Cut(instrument, "_")
	return quote
}
