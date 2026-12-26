Feature: AI agent - what the system allows when an agent opens a trade
  An AI model chooses the instrument, the direction, the stop-loss and the
  take-profit. The scenarios do not test the model's judgement: a scripted
  model stands in for it. They test what the system does with the decision:
  it sizes the trade, and it rejects a trade that breaks a limit.

  Background:
    Given an account with 10000 USD
    And the price of "EUR_USD" is 1.1700
    And the price of "GBP_USD" is 1.3000
    And the price of "AUD_USD" is 0.6500
    And the price of "NZD_USD" is 0.6000

  Scenario: The agent opens a trade and the system sizes it from the stop-loss
    When the agent "claude" opens a "long" trade on "EUR_USD" with a stop-loss at 1.1650 and a take-profit at 1.1800
    Then the action is accepted
    And the broker has 1 open trade
    And the trade is a "long" trade on "EUR_USD"
    And the trade has a stop-loss at 1.1650
    And the trade has a take-profit at 1.1800
    And a stop-loss hit would cost 2% of the account
    And the trade is labelled "claude"

  Scenario: A short trade has its stop-loss above the price
    When the agent "claude" opens a "short" trade on "EUR_USD" with a stop-loss at 1.1750
    Then the action is accepted
    And the trade is a "short" trade on "EUR_USD"
    And the trade has no take-profit
    And a stop-loss hit would cost 2% of the account

  Scenario: A trade without a stop-loss is rejected
    When the agent "claude" opens a "long" trade on "EUR_USD" without a stop-loss
    Then the action is rejected because "stop-loss"
    And no order was sent to the broker

  Scenario Outline: A trade that breaks a limit is rejected
    When the agent "claude" opens a "<side>" trade on "EUR_USD" with a stop-loss at <stop> and a take-profit at <target>
    Then the action is rejected because "<reason>"
    And no order was sent to the broker

    Examples:
      | side  | stop   | target | reason                                         |
      | long  | 1.1750 | 1.1800 | stop-loss 1.175 is on the wrong side           |
      | short | 1.1650 | 1.1600 | stop-loss 1.165 is on the wrong side           |
      | long  | 1.1650 | 1.1600 | take-profit 1.16 is on the wrong side          |
      | long  | 1.1000 | 1.1800 | stop-loss is more than 5% away from the price  |

  Scenario: An instrument outside the agent's list is rejected
    When the agent "claude" opens a "long" trade on "USD_JPY" with a stop-loss at 150.00
    Then the action is rejected because "is not allowed"
    And no order was sent to the broker

  Scenario: No entry when the spread is too wide for the stop
    Given the spread is 6 pips
    When the agent "claude" opens a "long" trade on "EUR_USD" with a stop-loss at 1.1650
    Then the action is rejected because "spread"
    And no order was sent to the broker

  Scenario: No entry when the market is closed
    Given the market is closed
    When the agent "claude" opens a "long" trade on "EUR_USD" with a stop-loss at 1.1650
    Then the action is rejected because "not tradeable now"
    And no order was sent to the broker

  Scenario: One trade per instrument
    Given the agent "claude" has opened a "long" trade on "EUR_USD" with a stop-loss at 1.1650
    When the agent "claude" opens a "long" trade on "EUR_USD" with a stop-loss at 1.1640
    Then the action is rejected because "one trade per instrument"
    And the broker has 1 open trade

  Scenario: At most 2 new trades in one run
    When in one run the agent "claude" opens "long" trades on "EUR_USD", "GBP_USD" and "AUD_USD"
    Then the action is rejected because "the limit per run"
    And the broker has 2 open trades

  Scenario: At most 3 open trades on the account
    Given the agent "claude" has opened a "long" trade on "EUR_USD" with a stop-loss at 1.1650
    And the agent "claude" has opened a "long" trade on "GBP_USD" with a stop-loss at 1.2950
    And the agent "claude" has opened a "long" trade on "AUD_USD" with a stop-loss at 0.6450
    When the agent "claude" opens a "long" trade on "NZD_USD" with a stop-loss at 0.5950
    Then the action is rejected because "3 trades are open, the limit"
    And the broker has 3 open trades

  Scenario: No new trade after the daily loss limit is reached
    Given the account lost 600 USD in a trade that closed today
    When the agent "claude" opens a "long" trade on "EUR_USD" with a stop-loss at 1.1650
    Then the action is rejected because "daily loss limit"
    And no order was sent to the broker

  Scenario: A loss from yesterday does not block today
    Given the account lost 600 USD in a trade that closed yesterday
    When the agent "claude" opens a "long" trade on "EUR_USD" with a stop-loss at 1.1650
    Then the action is accepted

  Scenario: A very tight stop does not buy a very large position
    Given the spread is 0.1 pips
    When the agent "claude" opens a "long" trade on "EUR_USD" with a stop-loss at 1.1695
    Then the action is accepted
    And the trade is worth at most 5 times the account
    And a stop-loss hit would cost less than 2% of the account

  Scenario: A dry run sends nothing to the broker
    Given the agents run in dry-run mode
    When the agent "claude" opens a "long" trade on "EUR_USD" with a stop-loss at 1.1650
    Then the action is accepted
    And the result of the action says "Dry run"
    And no order was sent to the broker

  Scenario: The agent refuses a live account
    Given the account is a live account
    When the agent "claude" opens a "long" trade on "EUR_USD" with a stop-loss at 1.1650
    Then the run is refused because "refuses a live account"
    And no order was sent to the broker

  Scenario: The agent trades a live account only when the setting allows it
    Given the account is a live account
    And the setting AGENT_ALLOW_LIVE is on
    When the agent "claude" opens a "long" trade on "EUR_USD" with a stop-loss at 1.1650
    Then the action is accepted
    And the broker has 1 open trade
