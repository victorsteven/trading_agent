Feature: Daily loss limit of the rule-based bot
  After the account lost more than 5% of the value it had at the start of the
  UTC day, the bot opens no new trade until the next day. Here the mean
  reversion strategy keeps buying a fall that does not stop.

  Scenario: After losing more than 5% in one day the bot opens no new trade that day
    Given an account with 10000 USD
    And the bot trades "EUR_USD" with the "meanrev" strategy
    And the price of "EUR_USD" has moved between 1.1690 and 1.1710 for 240 hours
    When the price falls to 1.1300 over 20 hours
    Then the bot has opened 3 "long" trades
    And every trade was closed by the stop-loss
    And the account has lost more than 5% that day
    And the strategy gave another buy signal later that day
