Feature: Mean reversion strategy - when the bot enters and exits
  The mean reversion strategy buys a stretched fall and sells a stretched
  rise: the hourly close must be outside the Bollinger band (20 bars, 2
  standard deviations) and the RSI must confirm it (below 30 to buy, above 70
  to sell). The bot closes the trade when the price is back at the middle of
  the band.

  Background:
    Given an account with 10000 USD
    And the bot trades "EUR_USD" with the "meanrev" strategy
    And the price of "EUR_USD" has moved between 1.1690 and 1.1710 for 240 hours

  Scenario: Do nothing while the price stays inside the band
    When the price moves between 1.1690 and 1.1710 for 48 hours
    Then the bot has opened no trades

  Scenario: Do not buy a fall below the band that the RSI does not confirm
    When the price falls to 1.1670 over 1 hour
    Then the price closed below the lower band while the bot watched
    But the RSI stayed above 30
    And the bot has opened no trades

  Scenario: Buy a sharp fall below the band
    When the price falls to 1.1650 over 1 hour
    Then the bot has opened 1 "long" trade
    And the trade was opened when the price closed below the lower band with an RSI below 30
    And the stop-loss is 2 times the average hourly range away from the entry price
    And a stop-loss hit would cost 2% of the account

  Scenario: Sell a sharp rise above the band
    When the price rises to 1.1750 over 1 hour
    Then the bot has opened 1 "short" trade
    And the trade was opened when the price closed above the upper band with an RSI above 70

  Scenario: Take the profit when the price is back at the middle of the band
    When the price falls to 1.1650 over 1 hour
    And the price rises to 1.1705 over 8 hours
    Then the trade was closed by the bot
    And the trade was closed when the price was back at the middle of the band
    And the trade made a profit

  Scenario: The stop-loss ends the trade when the fall goes on, and the bot buys the next signal
    When the price falls to 1.1650 over 1 hour
    And the price falls to 1.1610 over 1 hour
    Then the first trade was closed by the stop-loss
    And the first trade lost about 2% of the account
    And the bot has opened 2 "long" trades
    And the broker has 1 open trade
