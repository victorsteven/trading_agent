Feature: AI agent - how a trade of an agent ends
  A trade ends in one of three ways: the agent closes it, the broker closes
  it at the stop-loss, or the broker closes it at the take-profit. The broker
  works the stop-loss and the take-profit between two runs. An agent can move
  a stop-loss only toward the price, and manages only its own trades.

  Background:
    Given an account with 10000 USD
    And the price of "EUR_USD" is 1.1700
    And the agent "claude" has opened a "long" trade on "EUR_USD" with a stop-loss at 1.1650 and a take-profit at 1.1800

  Scenario: The broker closes the trade at the stop-loss between two runs
    When the price falls to 1.1640 over 1 hour
    Then the broker has 0 open trades
    And the trade was closed by the stop-loss
    And the trade lost about 2% of the account

  Scenario: The broker closes the trade at the take-profit between two runs
    When the price rises to 1.1810 over 4 hours
    Then the broker has 0 open trades
    And the trade was closed by the take-profit
    And the trade made about 4% of the account

  Scenario: The next run tells the agent how the trade ended
    When the price falls to 1.1640 over 1 hour
    And the agent "claude" runs and does nothing
    Then the agent "claude" was shown "Open trades (0)"
    And the agent "claude" was shown "Recently closed trades, newest first (1)"
    And the agent "claude" was shown "result -200.00 USD"

  Scenario: The agent closes its trade
    When the price rises to 1.1750 over 2 hours
    And the agent "claude" closes its trade
    Then the action is accepted
    And the broker has 0 open trades
    And the trade was closed by the agent
    And the trade made a profit

  Scenario: The agent moves the stop-loss toward the price to protect a profit
    When the price rises to 1.1750 over 2 hours
    And the agent "claude" moves the stop-loss of its trade to 1.1710
    Then the action is accepted
    And the trade has a stop-loss at 1.1710

  Scenario: After the stop-loss moved past the entry, a fall ends the trade with a profit
    When the price rises to 1.1750 over 2 hours
    And the agent "claude" moves the stop-loss of its trade to 1.1710
    And the price falls to 1.1700 over 1 hour
    Then the trade was closed by the stop-loss
    And the trade made a profit

  Scenario: The stop-loss cannot move away from the price
    When the agent "claude" moves the stop-loss of its trade to 1.1600
    Then the action is rejected because "does not reduce the risk"
    And the trade has a stop-loss at 1.1650

  Scenario: The stop-loss cannot move beyond the current price
    When the agent "claude" moves the stop-loss of its trade to 1.1720
    Then the action is rejected because "wrong side of the current price"
    And the trade has a stop-loss at 1.1650

  Scenario: An agent cannot close the trade of another agent
    When the agent "openai" closes the trade of "claude"
    Then the action is rejected because "you can change only your own trades"
    And the broker has 1 open trade

  Scenario: An agent cannot move the stop-loss of another agent's trade
    When the agent "openai" moves the stop-loss of the trade of "claude" to 1.1680
    Then the action is rejected because "you can change only your own trades"
    And the trade has a stop-loss at 1.1650

  Scenario: Another agent cannot open a second trade on the same instrument
    When the agent "openai" opens a "short" trade on "EUR_USD" with a stop-loss at 1.1750
    Then the action is rejected because "one trade per instrument on this account"
    And the broker has 1 open trade

  Scenario: A dry run closes nothing
    Given the agents run in dry-run mode
    When the agent "claude" closes its trade
    Then the result of the action says "Dry run"
    And the broker has 1 open trade
