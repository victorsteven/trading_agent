@postgres
Feature: The trades table follows the broker
  With PostgreSQL, the table "trades" holds a copy of the account's trades.
  The agent updates it from the broker at the end of every run, so a trade
  the broker closed between two runs shows up after the next run.

  These scenarios need a PostgreSQL database they may write to: set
  TEST_DATABASE_URL. Without it they are skipped.

  Background:
    Given an account with 10000 USD
    And the price of "EUR_USD" is 1.1700
    And the trades are copied to the PostgreSQL trades table

  Scenario: A new trade appears as open
    When the agent "claude" opens a "long" trade on "EUR_USD" with a stop-loss at 1.1650 and a take-profit at 1.1800
    Then the trades table shows the trade as "open"
    And the trades table shows the stop-loss 1.1650 and the first stop-loss 1.1650

  Scenario: A moved stop-loss is followed, and the first one is kept
    Given the agent "claude" has opened a "long" trade on "EUR_USD" with a stop-loss at 1.1650 and a take-profit at 1.1800
    When the price rises to 1.1750 over 2 hours
    And the agent "claude" moves the stop-loss of its trade to 1.1710
    Then the trades table shows the stop-loss 1.1710 and the first stop-loss 1.1650

  Scenario: A stop-loss hit between two runs shows up after the next run
    Given the agent "claude" has opened a "long" trade on "EUR_USD" with a stop-loss at 1.1650 and a take-profit at 1.1800
    When the price falls to 1.1640 over 1 hour
    And the agent "claude" runs and does nothing
    Then the trades table shows the trade as "closed"
    And the trades table shows the result -200.00
