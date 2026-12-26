Feature: Risk limits of the rule-based bot
  A signal is not enough to trade. The bot sizes every trade from its
  stop-loss, and skips a signal when a limit applies. The same market gives a
  buy signal in every scenario here: a pullback in an uptrend that ends.

  Background:
    Given an account with 10000 USD
    And the bot trades "EUR_USD" with the "trend" strategy
    And the price of "EUR_USD" has risen from 1.1000 to 1.2000 over 600 hours

  Scenario: Without a limit the signal becomes a trade
    When the price falls to 1.1850 over 40 hours
    And the price rises to 1.2150 over 80 hours, until the bot opens a trade
    Then the bot has opened 1 "long" trade
    And the trade has a stop-loss
    And a stop-loss hit would cost 2% of the account

  Scenario: The size follows the account value
    Given an account with 50000 USD
    When the price falls to 1.1850 over 40 hours
    And the price rises to 1.2150 over 80 hours, until the bot opens a trade
    Then a stop-loss hit would cost 2% of the account
    And a stop-loss hit would cost about 1000 USD

  Scenario: Skip the signal when the spread is too wide for the stop
    Given the spread is 5 pips
    When the price falls to 1.1850 over 40 hours
    And the price rises to 1.2150 over 80 hours
    Then the strategy gave a buy signal while the bot watched
    But the bot has opened no trades

  Scenario: Skip the signal when the market is closed
    Given the market is closed
    When the price falls to 1.1850 over 40 hours
    And the price rises to 1.2150 over 80 hours
    Then the strategy gave a buy signal while the bot watched
    But the bot has opened no trades

  Scenario: Skip the signal when the most open trades are reached
    Given 3 trades are already open on other instruments
    When the price falls to 1.1850 over 40 hours
    And the price rises to 1.2150 over 80 hours
    Then the strategy gave a buy signal while the bot watched
    But the bot has opened no trades

  Scenario: A dry run sends nothing to the broker
    Given the bot runs in dry-run mode
    When the price falls to 1.1850 over 40 hours
    And the price rises to 1.2150 over 80 hours
    Then the strategy gave a buy signal while the bot watched
    But no order was sent to the broker

  Scenario: One trade per instrument
    When the price falls to 1.1850 over 40 hours
    And the price rises to 1.2150 over 80 hours, until the bot opens a trade
    And the price rises to 1.1950 over 10 hours
    Then the bot has opened 1 trade
    And the broker has 1 open trade
