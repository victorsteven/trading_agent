package bdd

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	tradingagent "trading_agent"
	agentrepositories "trading_agent/internal/agent/repositories"
	"trading_agent/internal/entities"
	"trading_agent/internal/trading/strategies"
	"trading_agent/pkg/migrations"
)

// steps binds the sentences of the feature files to the world of a scenario.
type steps struct {
	*world
	db      *sql.DB // the PostgreSQL database of the trades table scenarios
	crossUp bool    // the direction of the cross the scenario last spoke about
}

func (s *steps) register(sc *godog.ScenarioContext) {
	// The account and the market.
	sc.Step(`^an account with (\d+) USD$`, s.anAccountWith)
	sc.Step(`^the price of "([^"]+)" is ([\d.]+)$`, s.thePriceIs)
	sc.Step(`^the price of "([^"]+)" has (?:risen|fallen) from ([\d.]+) to ([\d.]+) over (\d+) hours$`, s.thePriceHasMoved)
	sc.Step(`^the price of "([^"]+)" has moved between ([\d.]+) and ([\d.]+) for (\d+) hours$`, s.thePriceHasRanged)
	sc.Step(`^the spread is ([\d.]+) pips$`, s.theSpreadIs)
	sc.Step(`^the market is closed$`, s.theMarketIsClosed)
	sc.Step(`^(\d+) trades are already open on other instruments$`, s.tradesAreAlreadyOpen)
	sc.Step(`^the account lost (\d+) USD in a trade that closed (today|yesterday)$`, s.theAccountLost)
	sc.Step(`^the price (?:rises|falls) to ([\d.]+) over (\d+) hours?$`, s.thePriceMovesTo)
	sc.Step(`^the price (?:rises|falls) to ([\d.]+) over (\d+) hours?, until the bot opens a trade$`, s.thePriceMovesUntilATrade)
	sc.Step(`^the price stays at ([\d.]+) for (\d+) hours$`, s.thePriceMovesTo)
	sc.Step(`^the price moves between ([\d.]+) and ([\d.]+) for (\d+) hours$`, s.thePriceRanges)

	// The rule-based bot.
	sc.Step(`^the bot trades "([^"]+)" with the "([^"]+)" strategy$`, s.theBotTrades)
	sc.Step(`^the bot runs in dry-run mode$`, s.dryRunMode)
	sc.Step(`^the bot uses no take-profit$`, s.theBotUsesNoTakeProfit)
	sc.Step(`^the bot has opened (\d+|no) trades?$`, s.theBotHasOpened)
	sc.Step(`^the bot has opened (\d+) "(long|short)" trades?$`, s.theBotHasOpenedSide)
	sc.Step(`^the bot holds a "(long|short)" trade$`, s.theBotHolds)
	sc.Step(`^the bot holds no trade$`, s.theBotHoldsNoTrade)
	sc.Step(`^the trade was opened when the fast average crossed (above|below) the slow average$`, s.openedOnCross)
	sc.Step(`^the higher timeframe trend was (up|down) at that moment$`, s.trendWasAtEntry)
	sc.Step(`^the trade was opened when the price closed (below|above) the (?:lower|upper) band with an RSI (?:below|above) (\d+)$`, s.openedOutsideTheBand)
	sc.Step(`^the trade was opened when the price closed (above|below) the (?:high|low) of the previous (\d+) hours$`, s.openedOnBreakout)
	sc.Step(`^the stop-loss is (\d+) times the average hourly range away from the entry price$`, s.stopIsATRMultiple)
	sc.Step(`^the take-profit is (\d+) times as far from the entry price as the stop-loss$`, s.targetIsStopMultiple)
	sc.Step(`^the stop-loss is (above|below) the entry price$`, s.stopIsOnSide)
	sc.Step(`^the take-profit is (above|below) the entry price$`, s.targetIsOnSide)
	sc.Step(`^the fast average crossed (above|below) the slow average while the bot watched$`, s.crossedWhileWatched)
	sc.Step(`^the higher timeframe trend was (up|down) at every such cross$`, s.trendWasAtEveryCross)
	sc.Step(`^the price closed above the high of the previous (\d+) hours while the bot watched$`, s.brokeOutWhileWatched)
	sc.Step(`^the price closed below the lower band while the bot watched$`, s.closedBelowTheBandWhileWatched)
	sc.Step(`^the RSI stayed above (\d+)$`, s.theRSIStayedAbove)
	sc.Step(`^the strategy gave a buy signal while the bot watched$`, s.buySignalWhileWatched)
	sc.Step(`^the strategy gave another buy signal later that day$`, s.anotherBuySignalThatDay)
	sc.Step(`^the account has lost more than (\d+)% that day$`, s.theAccountHasLostMoreThan)
	sc.Step(`^every trade was closed by the stop-loss$`, s.everyTradeWasStopped)
	sc.Step(`^the trade was closed when the fast average was back below the slow average$`, s.closedOnCrossBack)
	sc.Step(`^the trade was closed when the price was back at the middle of the band$`, s.closedAtTheMiddle)
	sc.Step(`^the trade was closed when the price closed below the low of the previous (\d+) hours$`, s.closedOnRangeBreak)

	// Any trade.
	sc.Step(`^the broker has (\d+) open trades?$`, s.theBrokerHasOpenTrades)
	sc.Step(`^no order was sent to the broker$`, s.noOrderWasSent)
	sc.Step(`^the trade is a "(long|short)" trade on "([^"]+)"$`, s.theTradeIs)
	sc.Step(`^the trade has a stop-loss$`, s.theTradeHasAStop)
	sc.Step(`^the trade has a stop-loss at ([\d.]+)$`, s.theTradeHasStopAt)
	sc.Step(`^the trade has a take-profit at ([\d.]+)$`, s.theTradeHasTargetAt)
	sc.Step(`^the trade has no take-profit$`, s.theTradeHasNoTarget)
	sc.Step(`^the trade is labelled "([^"]+)"$`, s.theTradeIsLabelled)
	sc.Step(`^a stop-loss hit would cost (\d+)% of the account$`, s.stopCostsPercent)
	sc.Step(`^a stop-loss hit would cost less than (\d+)% of the account$`, s.stopCostsLessThan)
	sc.Step(`^a stop-loss hit would cost about (\d+) USD$`, s.stopCostsAbout)
	sc.Step(`^the trade is worth at most (\d+) times the account$`, s.tradeIsWorthAtMost)
	sc.Step(`^the (first )?trade was closed by the (stop-loss|take-profit|bot|agent)$`, s.theTradeWasClosedBy)
	sc.Step(`^the (first )?trade (lost|made) about (\d+)% of the account$`, s.theTradeResultIsAbout)
	sc.Step(`^the trade made a (profit|loss)$`, s.theTradeMadeA)
	sc.Step(`^the trade made a loss smaller than (\d+)% of the account$`, s.theTradeLostLessThan)

	// The AI agents.
	sc.Step(`^the agents run in dry-run mode$`, s.dryRunMode)
	sc.Step(`^the account is a live account$`, s.theAccountIsLive)
	sc.Step(`^the setting AGENT_ALLOW_LIVE is on$`, s.liveIsAllowed)
	sc.Step(`^the agents have a memory$`, s.theAgentsHaveAMemory)
	sc.Step(`^the agent "([^"]+)" (opens|has opened) a "(long|short)" trade on "([^"]+)" with a stop-loss at ([\d.]+)$`, s.theAgentOpens)
	sc.Step(`^the agent "([^"]+)" (opens|has opened) a "(long|short)" trade on "([^"]+)" with a stop-loss at ([\d.]+) and a take-profit at ([\d.]+)$`, s.theAgentOpensWithTarget)
	sc.Step(`^the agent "([^"]+)" (opens|has opened) a "(long|short)" trade on "([^"]+)" with a stop-loss at ([\d.]+) because "([^"]+)"$`, s.theAgentOpensBecause)
	sc.Step(`^the agent "([^"]+)" opens a "(long|short)" trade on "([^"]+)" without a stop-loss$`, s.theAgentOpensWithoutStop)
	sc.Step(`^in one run the agent "([^"]+)" opens "(long|short)" trades on "([^"]+)", "([^"]+)" and "([^"]+)"$`, s.theAgentOpensThree)
	sc.Step(`^the agent "([^"]+)" runs and does nothing$`, s.theAgentDoesNothing)
	sc.Step(`^the agent "([^"]+)" closes its trade$`, s.theAgentClosesItsTrade)
	sc.Step(`^the agent "([^"]+)" closes the trade of "([^"]+)"$`, s.theAgentClosesTheTradeOf)
	sc.Step(`^the agent "([^"]+)" moves the stop-loss of its trade to ([\d.]+)$`, s.theAgentMovesItsStop)
	sc.Step(`^the agent "([^"]+)" moves the stop-loss of the trade of "([^"]+)" to ([\d.]+)$`, s.theAgentMovesTheStopOf)
	sc.Step(`^the agent "([^"]+)" saved the note "([^"]+)" under the topic "([^"]+)"$`, s.theAgentSavedTheNote)
	sc.Step(`^the agent "([^"]+)" deletes its note$`, s.theAgentDeletesItsNote)
	sc.Step(`^the action is accepted$`, s.theActionIsAccepted)
	sc.Step(`^the action is rejected because "([^"]+)"$`, s.theActionIsRejected)
	sc.Step(`^the result of the action says "([^"]+)"$`, s.theResultSays)
	sc.Step(`^the run is refused because "([^"]+)"$`, s.theRunIsRefused)
	sc.Step(`^the agent "([^"]+)" was shown "([^"]+)"$`, s.theAgentWasShown)
	sc.Step(`^the agent "([^"]+)" was not shown "([^"]+)"$`, s.theAgentWasNotShown)
	sc.Step(`^the memory holds (\d+) runs? of "([^"]+)"$`, s.theMemoryHoldsRuns)
	sc.Step(`^the last run of "([^"]+)" holds the action "([^"]+)" with the reason "([^"]+)"$`, s.theLastRunHoldsTheAction)
	sc.Step(`^the last run of "([^"]+)" holds a rejected action$`, s.theLastRunHoldsARejection)

	// The trades table.
	sc.Step(`^the trades are copied to the PostgreSQL trades table$`, s.theTradesAreCopied)
	sc.Step(`^the trades table shows the trade as "(open|closed)"$`, s.theTableShowsStatus)
	sc.Step(`^the trades table shows the stop-loss ([\d.]+) and the first stop-loss ([\d.]+)$`, s.theTableShowsStops)
	sc.Step(`^the trades table shows the result (-?[\d.]+)$`, s.theTableShowsResult)
}

// ---- The account and the market ----

func (s *steps) anAccountWith(usd int) error {
	s.market.balance, s.startBalance = float64(usd), float64(usd)
	return nil
}

func (s *steps) thePriceIs(instrument string, price float64) error {
	s.market.add(instrument, price, 100)
	if s.market.current == "" {
		s.market.current = instrument
	}
	return nil
}

func (s *steps) thePriceHasMoved(instrument string, from, to float64, hours int) error {
	s.market.add(instrument, from, 1)
	return s.move(instrument, to, hours, false)
}

func (s *steps) thePriceHasRanged(instrument string, low, high float64, hours int) error {
	s.market.add(instrument, (low+high)/2, 1)
	return s.swing(instrument, low, high, hours, false)
}

func (s *steps) theSpreadIs(pips float64) error {
	s.market.spread = pips * pip
	return nil
}

func (s *steps) theMarketIsClosed() error {
	s.market.tradeable = false
	return nil
}

func (s *steps) tradesAreAlreadyOpen(count int) error {
	others := []string{"GBP_USD", "AUD_USD", "NZD_USD"}
	if count > len(others) {
		return fmt.Errorf("at most %d other instruments", len(others))
	}
	for _, name := range others[:count] {
		s.market.add(name, 1, 10)
		s.market.seed(name, 1000)
	}
	return nil
}

func (s *steps) theAccountLost(usd int, day string) error {
	at := s.now()
	if day == "yesterday" {
		at = at.Add(-24 * time.Hour)
	}
	s.market.lose(s.market.instruments[0], float64(usd), at)
	return nil
}

// instrument is the instrument a sentence without a name is about.
func (s *steps) instrument() (string, error) {
	if s.botMode {
		return s.cfg.Instruments[0], nil
	}
	if s.market.current == "" {
		return "", fmt.Errorf("the scenario has no price yet")
	}
	return s.market.current, nil
}

func (s *steps) thePriceMovesTo(target float64, hours int) error {
	instrument, err := s.instrument()
	if err != nil {
		return err
	}
	return s.move(instrument, target, hours, s.botMode)
}

func (s *steps) thePriceMovesUntilATrade(target float64, hours int) error {
	instrument, err := s.instrument()
	if err != nil {
		return err
	}
	return s.moveUntil(instrument, target, hours, true, true)
}

func (s *steps) thePriceRanges(low, high float64, hours int) error {
	instrument, err := s.instrument()
	if err != nil {
		return err
	}
	return s.swing(instrument, low, high, hours, s.botMode)
}

// ---- The rule-based bot ----

func (s *steps) theBotTrades(instrument, strategy string) error {
	s.cfg.Instruments, s.cfg.Strategy, s.botMode = []string{instrument}, strategy, true
	_, err := s.strategy()
	return err
}

// dryRunMode switches the bot and the agents to a dry run. Agents that ran
// before start again with the new setting.
func (s *steps) dryRunMode() error {
	s.dryRun = true
	clear(s.agents)
	clear(s.models)
	return nil
}

func (s *steps) theBotUsesNoTakeProfit() error {
	s.cfg.RewardRisk = 0
	return nil
}

func (s *steps) theBotHasOpened(count string) error {
	want := 0
	if count != "no" {
		want, _ = strconv.Atoi(count)
	}
	if got := len(s.market.orders); got != want {
		return fmt.Errorf("the bot opened %d trades, not %d", got, want)
	}
	return nil
}

func (s *steps) theBotHasOpenedSide(want int, side string) error {
	got := 0
	for _, o := range s.market.orders {
		if sideOf(o.Units) == side {
			got++
		}
	}
	if got != want || len(s.market.orders) != want {
		return fmt.Errorf("the bot opened %d trades, %d of them %s; want %d %s trades and no other", len(s.market.orders), got, side, want, side)
	}
	return nil
}

func sideOf(units float64) string {
	if units < 0 {
		return "short"
	}
	return "long"
}

func (s *steps) theBotHolds(side string) error {
	if len(s.market.open) != 1 || sideOf(s.market.open[0].Units) != side {
		return fmt.Errorf("the bot holds %d trades %v; want one %s trade", len(s.market.open), s.market.open, side)
	}
	return nil
}

func (s *steps) theBotHoldsNoTrade() error {
	if len(s.market.open) != 0 {
		return fmt.Errorf("the bot holds %d trades; want none", len(s.market.open))
	}
	return nil
}

// entry returns the trade opened last and the number of bars the bot had
// seen when it opened it.
func (s *steps) entry() (entities.Trade, int, error) {
	t, err := s.theTrade()
	return t, s.market.entryBar[t.ID], err
}

// exit returns the trade opened last and the number of bars the bot had seen
// when the trade closed.
func (s *steps) exit() (entities.Trade, int, error) {
	t, err := s.theTrade()
	if err != nil {
		return t, 0, err
	}
	n, ok := s.market.closeBar[t.ID]
	if !ok {
		return t, 0, fmt.Errorf("trade %s is still open", t.ID)
	}
	return t, n, nil
}

func (s *steps) openedOnCross(direction string) error {
	t, n, err := s.entry()
	if err != nil {
		return err
	}
	if !s.crossed(t.Instrument, n, direction == "above") {
		fast, slow, fastBefore, slowBefore := s.averages(s.market.bars[t.Instrument][:n])
		return fmt.Errorf("no cross %s on the entry bar: fast %g, slow %g; one bar before: fast %g, slow %g", direction, fast, slow, fastBefore, slowBefore)
	}
	return nil
}

func (s *steps) trendWasAtEntry(direction string) error {
	t, n, err := s.entry()
	if err != nil {
		return err
	}
	if s.trendUp(t.Instrument, n) != (direction == "up") {
		return fmt.Errorf("the higher timeframe trend was not %s when the trade was opened", direction)
	}
	return nil
}

func (s *steps) openedOutsideTheBand(side string, level int) error {
	t, n, err := s.entry()
	if err != nil {
		return err
	}
	_, lower, upper, rsi := s.band(t.Instrument, n)
	c := s.market.bars[t.Instrument][n-1].Close
	ok := c < lower && rsi < float64(level)
	if side == "above" {
		ok = c > upper && rsi > float64(level)
	}
	if !ok {
		return fmt.Errorf("the entry bar closed at %g with RSI %.1f; the band was %g to %g", c, rsi, lower, upper)
	}
	return nil
}

func (s *steps) openedOnBreakout(side string, hours int) error {
	t, n, err := s.entry()
	if err != nil {
		return err
	}
	return s.brokeTheRange(t.Instrument, n, hours, side)
}

func (s *steps) brokeTheRange(instrument string, n, hours int, side string) error {
	high, low := s.rangeBefore(instrument, n, hours)
	c := s.market.bars[instrument][n-1].Close
	if (side == "above" && c <= high) || (side == "below" && c >= low) {
		return fmt.Errorf("the bar closed at %g; the range of the %d hours before was %g to %g", c, hours, low, high)
	}
	return nil
}

func (s *steps) stopIsATRMultiple(multiple int) error {
	t, n, err := s.entry()
	if err != nil {
		return err
	}
	bars := s.market.bars[t.Instrument][:n]
	want := float64(multiple) * indicatorATR(bars, s.cfg.ATRPeriod)
	if got := math.Abs(t.Price - t.StopLoss); !near(got, want, 1e-7) {
		return fmt.Errorf("the stop-loss is %g away from the entry; %d times the average range is %g", got, multiple, want)
	}
	return nil
}

func (s *steps) targetIsStopMultiple(multiple int) error {
	t, err := s.theTrade()
	if err != nil {
		return err
	}
	stop, target := math.Abs(t.Price-t.StopLoss), math.Abs(t.TakeProfit-t.Price)
	if t.TakeProfit == 0 || !near(target, float64(multiple)*stop, 1e-7) {
		return fmt.Errorf("the take-profit is %g away from the entry and the stop-loss %g", target, stop)
	}
	return nil
}

func (s *steps) stopIsOnSide(side string) error {
	t, err := s.theTrade()
	if err != nil {
		return err
	}
	if t.StopLoss == 0 || (t.StopLoss > t.Price) != (side == "above") {
		return fmt.Errorf("entry %g, stop-loss %g", t.Price, t.StopLoss)
	}
	return nil
}

func (s *steps) targetIsOnSide(side string) error {
	t, err := s.theTrade()
	if err != nil {
		return err
	}
	if t.TakeProfit == 0 || (t.TakeProfit > t.Price) != (side == "above") {
		return fmt.Errorf("entry %g, take-profit %g", t.Price, t.TakeProfit)
	}
	return nil
}

func (s *steps) crossedWhileWatched(direction string) error {
	s.crossUp = direction == "above"
	once, _ := s.watched(func(instrument string, n int) bool { return s.crossed(instrument, n, direction == "above") })
	if !once {
		return fmt.Errorf("the fast average never crossed %s the slow average while the bot watched", direction)
	}
	return nil
}

// trendWasAtEveryCross checks the higher timeframe trend on every bar on
// which the averages crossed the way the scenario said before.
func (s *steps) trendWasAtEveryCross(direction string) error {
	_, always := s.watched(func(instrument string, n int) bool {
		return !s.crossed(instrument, n, s.crossUp) || s.trendUp(instrument, n) == (direction == "up")
	})
	if !always {
		return fmt.Errorf("the higher timeframe trend was not %s at every cross", direction)
	}
	return nil
}

func (s *steps) brokeOutWhileWatched(hours int) error {
	once, _ := s.watched(func(instrument string, n int) bool { return s.brokeTheRange(instrument, n, hours, "above") == nil })
	if !once {
		return fmt.Errorf("no bar closed above the high of the previous %d hours while the bot watched", hours)
	}
	return nil
}

func (s *steps) closedBelowTheBandWhileWatched() error {
	once, _ := s.watched(func(instrument string, n int) bool {
		_, lower, _, _ := s.band(instrument, n)
		return s.market.bars[instrument][n-1].Close < lower
	})
	if !once {
		return fmt.Errorf("no bar closed below the lower band while the bot watched")
	}
	return nil
}

func (s *steps) theRSIStayedAbove(level int) error {
	_, always := s.watched(func(instrument string, n int) bool {
		_, _, _, rsi := s.band(instrument, n)
		return rsi > float64(level)
	})
	if !always {
		return fmt.Errorf("the RSI fell to %d or lower while the bot watched", level)
	}
	return nil
}

func (s *steps) buySignalWhileWatched() error {
	var failed error
	once, _ := s.watched(func(instrument string, n int) bool {
		d, err := s.decision(instrument, n)
		if err != nil {
			failed = err
		}
		return d.Entry == strategies.Long
	})
	if failed != nil {
		return failed
	}
	if !once {
		return fmt.Errorf("the strategy gave no buy signal while the bot watched")
	}
	return nil
}

// anotherBuySignalThatDay checks that the strategy asked for one more trade
// after the last trade had closed, on the same UTC day.
func (s *steps) anotherBuySignalThatDay() error {
	t, closedAfter, err := s.exit()
	if err != nil {
		return err
	}
	bars := s.market.bars[t.Instrument]
	day := t.CloseTime.UTC().Format(time.DateOnly)
	for n := closedAfter + 1; n <= len(bars); n++ {
		if bars[n-1].Time.Add(time.Hour).UTC().Format(time.DateOnly) != day {
			break
		}
		d, err := s.decision(t.Instrument, n)
		if err != nil {
			return err
		}
		if d.Entry == strategies.Long {
			return nil
		}
	}
	return fmt.Errorf("the strategy gave no further buy signal on %s after the last trade closed", day)
}

func (s *steps) theAccountHasLostMoreThan(percent int) error {
	lost := (s.startBalance - s.market.balance) / s.startBalance * 100
	if lost <= float64(percent) {
		return fmt.Errorf("the account lost %.2f%%, not more than %d%%", lost, percent)
	}
	return nil
}

func (s *steps) everyTradeWasStopped() error {
	if len(s.market.open) != 0 || len(s.market.closed) == 0 {
		return fmt.Errorf("%d trades are open and %d closed", len(s.market.open), len(s.market.closed))
	}
	for _, t := range s.market.closed {
		if reason := s.market.closeReason[t.ID]; reason != closedByStopLoss {
			return fmt.Errorf("trade %s was closed by the %s", t.ID, reason)
		}
	}
	return nil
}

func (s *steps) closedOnCrossBack() error {
	t, n, err := s.exit()
	if err != nil {
		return err
	}
	fast, slow, fastBefore, slowBefore := s.averages(s.market.bars[t.Instrument][:n])
	if !(fast < slow) || !(fastBefore >= slowBefore) {
		return fmt.Errorf("on the exit bar: fast %g, slow %g; one bar before: fast %g, slow %g", fast, slow, fastBefore, slowBefore)
	}
	return nil
}

func (s *steps) closedAtTheMiddle() error {
	t, n, err := s.exit()
	if err != nil {
		return err
	}
	bars := s.market.bars[t.Instrument]
	mid, _, _, _ := s.band(t.Instrument, n)
	midBefore, _, _, _ := s.band(t.Instrument, n-1)
	c, before := bars[n-1].Close, bars[n-2].Close
	// A long trade: this bar closed at or above the middle, the one before below it.
	if t.Units > 0 && (c < mid || before >= midBefore) || t.Units < 0 && (c > mid || before <= midBefore) {
		return fmt.Errorf("the exit bar closed at %g with the middle at %g; the bar before at %g with the middle at %g", c, mid, before, midBefore)
	}
	return nil
}

func (s *steps) closedOnRangeBreak(hours int) error {
	t, n, err := s.exit()
	if err != nil {
		return err
	}
	if err := s.brokeTheRange(t.Instrument, n, hours, "below"); err != nil {
		return err
	}
	if s.brokeTheRange(t.Instrument, n-1, hours, "below") == nil {
		return fmt.Errorf("the bar before the exit bar had already closed below the range")
	}
	return nil
}

// ---- Any trade ----

func (s *steps) theBrokerHasOpenTrades(want int) error {
	if got := len(s.market.open); got != want {
		return fmt.Errorf("the broker has %d open trades, not %d", got, want)
	}
	return nil
}

func (s *steps) noOrderWasSent() error {
	if got := len(s.market.orders); got != 0 {
		return fmt.Errorf("%d orders were sent to the broker", got)
	}
	return nil
}

func (s *steps) theTradeIs(side, instrument string) error {
	t, err := s.theTrade()
	if err != nil {
		return err
	}
	if sideOf(t.Units) != side || t.Instrument != instrument {
		return fmt.Errorf("the trade is %s %s", sideOf(t.Units), t.Instrument)
	}
	return nil
}

func (s *steps) theTradeHasAStop() error {
	t, err := s.theTrade()
	if err != nil {
		return err
	}
	if t.StopLoss == 0 {
		return fmt.Errorf("the trade has no stop-loss")
	}
	return nil
}

func (s *steps) theTradeHasStopAt(price float64) error {
	t, err := s.theTrade()
	if err != nil {
		return err
	}
	if !near(t.StopLoss, price, 1e-9) {
		return fmt.Errorf("the stop-loss is at %g, not %g", t.StopLoss, price)
	}
	return nil
}

func (s *steps) theTradeHasTargetAt(price float64) error {
	t, err := s.theTrade()
	if err != nil {
		return err
	}
	if !near(t.TakeProfit, price, 1e-9) {
		return fmt.Errorf("the take-profit is at %g, not %g", t.TakeProfit, price)
	}
	return nil
}

func (s *steps) theTradeHasNoTarget() error {
	t, err := s.theTrade()
	if err != nil {
		return err
	}
	if t.TakeProfit != 0 {
		return fmt.Errorf("the trade has a take-profit at %g", t.TakeProfit)
	}
	return nil
}

func (s *steps) theTradeIsLabelled(label string) error {
	t, err := s.theTrade()
	if err != nil {
		return err
	}
	if t.Tag != label {
		return fmt.Errorf("the trade is labelled %q", t.Tag)
	}
	return nil
}

// stopCostsPercent checks the size of the trade: a stop-loss hit costs the
// given share of the account value at the entry. The size is rounded down to
// whole units, so the cost may be a little under the share, never over it.
func (s *steps) stopCostsPercent(percent int) error {
	t, err := s.theTrade()
	if err != nil {
		return err
	}
	want := s.market.navAtEntry[t.ID] * float64(percent) / 100
	if got := stopCost(t); got > want+1e-6 || got < want*0.995 {
		return fmt.Errorf("a stop-loss hit costs %.2f; %d%% of the account is %.2f", got, percent, want)
	}
	return nil
}

func (s *steps) stopCostsLessThan(percent int) error {
	t, err := s.theTrade()
	if err != nil {
		return err
	}
	limit := s.market.navAtEntry[t.ID] * float64(percent) / 100
	if got := stopCost(t); got >= limit*0.99 {
		return fmt.Errorf("a stop-loss hit costs %.2f; %d%% of the account is %.2f", got, percent, limit)
	}
	return nil
}

func (s *steps) stopCostsAbout(usd int) error {
	t, err := s.theTrade()
	if err != nil {
		return err
	}
	if got := stopCost(t); !near(got, float64(usd), float64(usd)*0.01) {
		return fmt.Errorf("a stop-loss hit costs %.2f, not about %d", got, usd)
	}
	return nil
}

func (s *steps) tradeIsWorthAtMost(times int) error {
	t, err := s.theTrade()
	if err != nil {
		return err
	}
	worth, limit := math.Abs(t.Units)*t.Price, float64(times)*s.market.navAtEntry[t.ID]
	if worth > limit || worth < limit*0.99 {
		return fmt.Errorf("the trade is worth %.2f; %d times the account is %.2f, and the size should be capped right at it", worth, times, limit)
	}
	return nil
}

// closed returns the closed trade a sentence is about: the first trade of
// the scenario, or the one opened last.
func (s *steps) closed(first string) (entities.Trade, error) {
	if first == "" {
		t, _, err := s.exit()
		return t, err
	}
	if len(s.market.ids) == 0 {
		return entities.Trade{}, fmt.Errorf("no trade was opened")
	}
	t, _ := s.market.trade(s.market.ids[0])
	if _, ok := s.market.closeBar[t.ID]; !ok {
		return t, fmt.Errorf("trade %s is still open", t.ID)
	}
	return t, nil
}

func (s *steps) theTradeWasClosedBy(first, who string) error {
	t, err := s.closed(first)
	if err != nil {
		return err
	}
	want := who
	if who == "bot" || who == "agent" {
		want = closedByTrader
	}
	if got := s.market.closeReason[t.ID]; got != want {
		return fmt.Errorf("the trade was closed by the %s, not by the %s", got, who)
	}
	return nil
}

// result returns the result of the closed trade as a percentage of the
// account value at its entry.
func (s *steps) result() (float64, error) {
	t, _, err := s.exit()
	if err != nil {
		return 0, err
	}
	return t.RealizedPL / s.market.navAtEntry[t.ID] * 100, nil
}

func (s *steps) theTradeResultIsAbout(first, direction string, percent int) error {
	t, err := s.closed(first)
	if err != nil {
		return err
	}
	got := t.RealizedPL / s.market.navAtEntry[t.ID] * 100
	want := float64(percent)
	if direction == "lost" {
		want = -want
	}
	if !near(got, want, 0.1) {
		return fmt.Errorf("the trade made %+.2f%% of the account, not about %+.0f%%", got, want)
	}
	return nil
}

func (s *steps) theTradeMadeA(what string) error {
	got, err := s.result()
	if err != nil {
		return err
	}
	if (what == "profit") != (got > 0) || got == 0 {
		return fmt.Errorf("the trade made %+.2f%% of the account", got)
	}
	return nil
}

func (s *steps) theTradeLostLessThan(percent int) error {
	got, err := s.result()
	if err != nil {
		return err
	}
	if got >= 0 || got <= -float64(percent)+0.1 {
		return fmt.Errorf("the trade made %+.2f%% of the account; want a loss clearly smaller than %d%%", got, percent)
	}
	return nil
}

// ---- The AI agents ----

func (s *steps) theAccountIsLive() error {
	s.cfg.Env = "live"
	return nil
}

func (s *steps) liveIsAllowed() error {
	s.cfg.AgentAllowLive = true
	return nil
}

func (s *steps) theAgentsHaveAMemory() error {
	memory, err := agentrepositories.NewMemoryRepository(filepath.Join(s.dir, "agent-memory.db"))
	if err != nil {
		return err
	}
	s.memory = memory
	s.cleanup = append(s.cleanup, func() { memory.Close() })
	return nil
}

// open runs the agent with one open_trade call. With mustWork set, the step
// is a precondition and fails when the trade was not opened.
func (s *steps) open(agent, verb string, input map[string]any) error {
	if _, ok := input["reason"]; !ok {
		input["reason"] = "scenario"
	}
	s.run(agent, toolCall{"open_trade", input})
	if verb != "has opened" {
		return nil
	}
	action, err := s.lastAction()
	if err != nil {
		return err
	}
	if action.Rejected {
		return fmt.Errorf("the trade of the precondition was not opened: %s", action.Result)
	}
	return nil
}

func (s *steps) theAgentOpens(agent, verb, side, instrument string, stop float64) error {
	return s.open(agent, verb, map[string]any{"instrument": instrument, "side": side, "stop_loss": stop})
}

func (s *steps) theAgentOpensWithTarget(agent, verb, side, instrument string, stop, target float64) error {
	return s.open(agent, verb, map[string]any{"instrument": instrument, "side": side, "stop_loss": stop, "take_profit": target})
}

func (s *steps) theAgentOpensBecause(agent, verb, side, instrument string, stop float64, reason string) error {
	return s.open(agent, verb, map[string]any{"instrument": instrument, "side": side, "stop_loss": stop, "reason": reason})
}

func (s *steps) theAgentOpensWithoutStop(agent, side, instrument string) error {
	return s.open(agent, "opens", map[string]any{"instrument": instrument, "side": side})
}

// theAgentOpensThree makes three open_trade calls in one run, each with a
// stop-loss 50 pips from the price.
func (s *steps) theAgentOpensThree(agent, side, first, second, third string) error {
	var calls []toolCall
	for _, instrument := range []string{first, second, third} {
		if _, ok := s.market.bars[instrument]; !ok {
			return fmt.Errorf("the scenario has no price for %s", instrument)
		}
		stop := s.market.last(instrument) - 50*pip
		if side == "short" {
			stop = s.market.last(instrument) + 50*pip
		}
		calls = append(calls, toolCall{"open_trade", map[string]any{"instrument": instrument, "side": side, "stop_loss": stop, "reason": "scenario"}})
	}
	s.run(agent, calls...)
	return nil
}

func (s *steps) theAgentDoesNothing(agent string) error {
	s.run(agent)
	return s.lastErr
}

func (s *steps) theAgentClosesItsTrade(agent string) error {
	return s.theAgentClosesTheTradeOf(agent, agent)
}

func (s *steps) theAgentClosesTheTradeOf(agent, owner string) error {
	t, err := s.tradeOf(owner)
	if err != nil {
		return err
	}
	s.run(agent, toolCall{"close_trade", map[string]any{"trade_id": t.ID, "reason": "scenario"}})
	return nil
}

func (s *steps) theAgentMovesItsStop(agent string, price float64) error {
	return s.theAgentMovesTheStopOf(agent, agent, price)
}

func (s *steps) theAgentMovesTheStopOf(agent, owner string, price float64) error {
	t, err := s.tradeOf(owner)
	if err != nil {
		return err
	}
	s.run(agent, toolCall{"move_stop_loss", map[string]any{"trade_id": t.ID, "stop_loss": price, "reason": "scenario"}})
	return nil
}

func (s *steps) theAgentSavedTheNote(agent, text, topic string) error {
	s.run(agent, toolCall{"save_note", map[string]any{"topic": topic, "text": text}})
	if s.lastErr != nil {
		return s.lastErr
	}
	if result := s.models[agent].results[0]; !strings.HasPrefix(result, "Saved as note") {
		return fmt.Errorf("the note was not saved: %s", result)
	}
	return nil
}

func (s *steps) theAgentDeletesItsNote(agent string) error {
	if s.memory == nil {
		return fmt.Errorf("the agents have no memory in this scenario")
	}
	notes, err := s.memory.Notes(context.Background(), agent)
	if err != nil {
		return err
	}
	if len(notes) != 1 {
		return fmt.Errorf("the agent %s has %d notes, not 1", agent, len(notes))
	}
	s.run(agent, toolCall{"delete_note", map[string]any{"note_id": notes[0].ID}})
	if result := s.models[agent].results[0]; !strings.HasPrefix(result, "Deleted note") {
		return fmt.Errorf("the note was not deleted: %s", result)
	}
	return s.lastErr
}

func (s *steps) theActionIsAccepted() error {
	action, err := s.lastAction()
	if err != nil {
		return err
	}
	if action.Rejected {
		return fmt.Errorf("the action was rejected: %s", action.Result)
	}
	return nil
}

func (s *steps) theActionIsRejected(because string) error {
	action, err := s.lastAction()
	if err != nil {
		return err
	}
	if !action.Rejected || !strings.HasPrefix(action.Result, "Rejected: ") {
		return fmt.Errorf("the action was not rejected by a limit: %s", action.Result)
	}
	if !strings.Contains(action.Result, because) {
		return fmt.Errorf("the action was rejected for another reason: %s", action.Result)
	}
	return nil
}

func (s *steps) theResultSays(text string) error {
	action, err := s.lastAction()
	if err != nil {
		return err
	}
	if !strings.Contains(action.Result, text) {
		return fmt.Errorf("the result is: %s", action.Result)
	}
	return nil
}

func (s *steps) theRunIsRefused(because string) error {
	if s.lastErr == nil {
		return fmt.Errorf("the run was not refused")
	}
	if !strings.Contains(s.lastErr.Error(), because) {
		return fmt.Errorf("the run failed for another reason: %v", s.lastErr)
	}
	return nil
}

// shown returns the first message of the agent's last run.
func (s *steps) shown(agent string) (string, error) {
	model, ok := s.models[agent]
	if !ok || len(model.prompts) == 0 {
		return "", fmt.Errorf("the agent %s has not run", agent)
	}
	return model.prompts[len(model.prompts)-1], nil
}

func (s *steps) theAgentWasShown(agent, text string) error {
	prompt, err := s.shown(agent)
	if err != nil {
		return err
	}
	if !strings.Contains(prompt, text) {
		return fmt.Errorf("the first message of the run does not hold %q:\n%s", text, prompt)
	}
	return nil
}

func (s *steps) theAgentWasNotShown(agent, text string) error {
	prompt, err := s.shown(agent)
	if err != nil {
		return err
	}
	if strings.Contains(prompt, text) {
		return fmt.Errorf("the first message of the run holds %q:\n%s", text, prompt)
	}
	return nil
}

func (s *steps) lastRun(agent string) (entities.AgentRun, error) {
	if s.memory == nil {
		return entities.AgentRun{}, fmt.Errorf("the agents have no memory in this scenario")
	}
	runs, err := s.memory.RecentRuns(context.Background(), agent, 1)
	if err != nil {
		return entities.AgentRun{}, err
	}
	if len(runs) == 0 {
		return entities.AgentRun{}, fmt.Errorf("the memory holds no run of %s", agent)
	}
	return runs[0], nil
}

func (s *steps) theMemoryHoldsRuns(want int, agent string) error {
	if s.memory == nil {
		return fmt.Errorf("the agents have no memory in this scenario")
	}
	runs, err := s.memory.RecentRuns(context.Background(), agent, 100)
	if err != nil {
		return err
	}
	if len(runs) != want {
		return fmt.Errorf("the memory holds %d runs of %s, not %d", len(runs), agent, want)
	}
	return nil
}

func (s *steps) theLastRunHoldsTheAction(agent, tool, reason string) error {
	run, err := s.lastRun(agent)
	if err != nil {
		return err
	}
	for _, action := range run.ParsedActions() {
		if action.Tool == tool && action.Reason() == reason {
			return nil
		}
	}
	return fmt.Errorf("the run holds the actions %s", run.Actions)
}

func (s *steps) theLastRunHoldsARejection(agent string) error {
	run, err := s.lastRun(agent)
	if err != nil {
		return err
	}
	for _, action := range run.ParsedActions() {
		if action.Rejected {
			return nil
		}
	}
	return fmt.Errorf("the run holds no rejected action: %s", run.Actions)
}

// ---- The trades table ----

// theTradesAreCopied connects the agents to the trades table of the database
// at TEST_DATABASE_URL. The scenario uses an account ID of its own, so it
// reads and deletes only its own rows.
func (s *steps) theTradesAreCopied() error {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		return godog.ErrSkip
	}
	ctx := context.Background()
	if err := migrations.Up(ctx, tradingagent.Migrations, url); err != nil {
		return err
	}
	repository, err := agentrepositories.NewPostgresMemoryRepository(ctx, url)
	if err != nil {
		return err
	}
	db, err := sql.Open("pgx", url)
	if err != nil {
		return err
	}
	s.db, s.trades = db, repository
	s.account = fmt.Sprintf("bdd-%d", time.Now().UnixNano())
	s.cleanup = append(s.cleanup, func() {
		db.Exec(`DELETE FROM trades WHERE account_id = $1`, s.account)
		db.Close()
		repository.Close()
	})
	return nil
}

type tradeRow struct {
	status           string
	stop, firstStop  sql.NullFloat64
	result           sql.NullFloat64
	closedAt         sql.NullTime
	agent, direction string
}

func (s *steps) row() (tradeRow, error) {
	t, err := s.theTrade()
	if err != nil {
		return tradeRow{}, err
	}
	var r tradeRow
	err = s.db.QueryRow(`SELECT status, stop_loss, initial_stop_loss, realized_pl, closed_at, agent, side FROM trades WHERE account_id = $1 AND broker_trade_id = $2`,
		s.account, t.ID).Scan(&r.status, &r.stop, &r.firstStop, &r.result, &r.closedAt, &r.agent, &r.direction)
	if err != nil {
		return r, fmt.Errorf("read trade %s from the trades table: %w", t.ID, err)
	}
	if r.agent != t.Tag || r.direction != sideOf(t.Units) {
		return r, fmt.Errorf("the row says %s by %q; the trade is %s by %q", r.direction, r.agent, sideOf(t.Units), t.Tag)
	}
	return r, nil
}

func (s *steps) theTableShowsStatus(status string) error {
	r, err := s.row()
	if err != nil {
		return err
	}
	if r.status != status || r.closedAt.Valid != (status == "closed") {
		return fmt.Errorf("the row has the status %q and closed_at set: %t", r.status, r.closedAt.Valid)
	}
	return nil
}

func (s *steps) theTableShowsStops(stop, first float64) error {
	r, err := s.row()
	if err != nil {
		return err
	}
	if !r.stop.Valid || !r.firstStop.Valid || !near(r.stop.Float64, stop, 1e-9) || !near(r.firstStop.Float64, first, 1e-9) {
		return fmt.Errorf("the row has the stop-loss %v and the first stop-loss %v", r.stop, r.firstStop)
	}
	return nil
}

func (s *steps) theTableShowsResult(result float64) error {
	r, err := s.row()
	if err != nil {
		return err
	}
	if !r.result.Valid || !near(r.result.Float64, result, 0.01) {
		return fmt.Errorf("the row has the result %v", r.result)
	}
	return nil
}
