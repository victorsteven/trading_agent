Feature: Trend strategy - when the bot enters and exits
  The trend strategy buys when the fast average (EMA 20) crosses above the
  slow average (EMA 50) on hourly bars, but only when the four-hour trend
  points up as well. It sells short on the mirror image. A trade ends at its
  stop-loss, at its take-profit, or when the averages cross back.

  Background:
    Given an account with 10000 USD
    And the bot trades "EUR_USD" with the "trend" strategy

  Scenario: Buy when a pullback in an uptrend ends
    Given the price of "EUR_USD" has risen from 1.1000 to 1.2000 over 600 hours
    When the price falls to 1.1850 over 40 hours
    And the price rises to 1.2150 over 80 hours, until the bot opens a trade
    Then the bot has opened 1 "long" trade
    And the trade was opened when the fast average crossed above the slow average
    And the higher timeframe trend was up at that moment
    And the stop-loss is 2 times the average hourly range away from the entry price
    And the take-profit is 2 times as far from the entry price as the stop-loss
    And a stop-loss hit would cost 2% of the account

  Scenario: Sell short when a bounce in a downtrend ends
    Given the price of "EUR_USD" has fallen from 1.2000 to 1.1000 over 600 hours
    When the price rises to 1.1150 over 40 hours
    And the price falls to 1.0850 over 80 hours, until the bot opens a trade
    Then the bot has opened 1 "short" trade
    And the trade was opened when the fast average crossed below the slow average
    And the higher timeframe trend was down at that moment
    And the stop-loss is above the entry price
    And the take-profit is below the entry price

  Scenario: Do not buy against the higher timeframe trend
    Given the price of "EUR_USD" has fallen from 1.2000 to 1.1000 over 600 hours
    When the price rises to 1.1300 over 80 hours
    Then the fast average crossed above the slow average while the bot watched
    But the higher timeframe trend was down at every such cross
    And the bot has opened no trades

  Scenario: Do not sell short during a pullback in an uptrend
    Given the price of "EUR_USD" has risen from 1.1000 to 1.2000 over 600 hours
    When the price falls to 1.1850 over 40 hours
    Then the fast average crossed below the slow average while the bot watched
    But the higher timeframe trend was up at every such cross
    And the bot has opened no trades

  Scenario: The trade ends at the take-profit when the trend continues
    Given the price of "EUR_USD" has risen from 1.1000 to 1.2000 over 600 hours
    When the price falls to 1.1850 over 40 hours
    And the price rises to 1.2150 over 80 hours
    Then the bot has opened 1 "long" trade
    And the trade was closed by the take-profit
    And the trade made about 4% of the account
    And the bot holds no trade

  Scenario: The trade ends at the stop-loss when the price turns sharply
    Given the price of "EUR_USD" has risen from 1.1000 to 1.2000 over 600 hours
    When the price falls to 1.1850 over 40 hours
    And the price rises to 1.2150 over 80 hours, until the bot opens a trade
    And the price falls to 1.1880 over 2 hours
    Then the trade was closed by the stop-loss
    And the trade lost about 2% of the account

  Scenario: The bot closes the trade itself when the averages cross back
    Given the price of "EUR_USD" has risen from 1.1000 to 1.2000 over 600 hours
    When the price falls to 1.1850 over 40 hours
    And the price rises to 1.2150 over 80 hours, until the bot opens a trade
    And the price falls to 1.1925 over 40 hours
    And the price falls to 1.1915 over 60 hours
    Then the trade was closed by the bot
    And the trade was closed when the fast average was back below the slow average
    And the trade made a loss smaller than 2% of the account

  Scenario: The bot keeps the trade while the trend holds
    Given the price of "EUR_USD" has risen from 1.1000 to 1.2000 over 600 hours
    When the price falls to 1.1850 over 40 hours
    And the price rises to 1.2150 over 80 hours, until the bot opens a trade
    And the price rises to 1.1950 over 10 hours
    Then the bot holds a "long" trade
    And the bot has opened 1 trade
