Feature: Breakout strategy - when the bot enters and exits
  The breakout strategy buys when the hourly close breaks above the highest
  high of the previous 20 hours, but only when the four-hour trend points up.
  It sells short on the mirror image. The bot closes the trade when the close
  breaks the range of the previous 10 hours the other way.

  Background:
    Given an account with 10000 USD
    And the bot trades "EUR_USD" with the "breakout" strategy

  Scenario: Buy a close above the recent range in an uptrend
    Given the price of "EUR_USD" has risen from 1.1000 to 1.2000 over 600 hours
    When the price stays at 1.2000 for 40 hours
    And the price rises to 1.2100 over 10 hours, until the bot opens a trade
    Then the bot has opened 1 "long" trade
    And the trade was opened when the price closed above the high of the previous 20 hours
    And the higher timeframe trend was up at that moment
    And the stop-loss is 2 times the average hourly range away from the entry price
    And the take-profit is 2 times as far from the entry price as the stop-loss

  Scenario: Sell short a close below the recent range in a downtrend
    Given the price of "EUR_USD" has fallen from 1.2000 to 1.1000 over 600 hours
    When the price stays at 1.1000 for 40 hours
    And the price falls to 1.0900 over 10 hours, until the bot opens a trade
    Then the bot has opened 1 "short" trade
    And the trade was opened when the price closed below the low of the previous 20 hours
    And the higher timeframe trend was down at that moment

  Scenario: Do not buy a breakout against the higher timeframe trend
    Given the price of "EUR_USD" has fallen from 1.2000 to 1.1000 over 600 hours
    When the price stays at 1.1000 for 40 hours
    And the price rises to 1.1100 over 10 hours
    Then the price closed above the high of the previous 20 hours while the bot watched
    And the bot has opened no trades

  Scenario: Buy only the first bar of a breakout
    Given the price of "EUR_USD" has risen from 1.1000 to 1.2000 over 600 hours
    When the price stays at 1.2000 for 40 hours
    And the price rises to 1.2100 over 10 hours
    Then the bot has opened 1 trade
    And the trade was closed by the take-profit
    And the trade made about 4% of the account

  Scenario: Without a take-profit the bot closes the trade when the range breaks the other way
    Given the bot uses no take-profit
    And the price of "EUR_USD" has risen from 1.1000 to 1.2000 over 600 hours
    When the price stays at 1.2000 for 40 hours
    And the price rises to 1.2100 over 10 hours
    And the price falls to 1.2020 over 10 hours
    Then the bot has opened 1 trade
    And the trade has no take-profit
    And the trade was closed by the bot
    And the trade was closed when the price closed below the low of the previous 10 hours
    And the trade made a profit
