Feature: AI agent - what an agent remembers between runs
  Every run is recorded with its trading actions and the reasons the model
  gave. An agent can also save notes. Both are shown to the agent at the
  start of its next run, and each agent sees only its own.

  Background:
    Given an account with 10000 USD
    And the price of "EUR_USD" is 1.1700
    And the agents have a memory

  Scenario: A run is recorded with the action and its reason
    When the agent "claude" opens a "long" trade on "EUR_USD" with a stop-loss at 1.1650 because "pullback to support in an uptrend"
    Then the memory holds 1 run of "claude"
    And the last run of "claude" holds the action "open_trade" with the reason "pullback to support in an uptrend"

  Scenario: The next run shows the agent its last run
    Given the agent "claude" has opened a "long" trade on "EUR_USD" with a stop-loss at 1.1650 because "pullback to support in an uptrend"
    When the agent "claude" runs and does nothing
    Then the agent "claude" was shown "Reason given: pullback to support in an uptrend"

  Scenario: A rejected action is recorded too
    When the agent "claude" opens a "long" trade on "EUR_USD" with a stop-loss at 1.1750
    Then the action is rejected because "wrong side"
    And the last run of "claude" holds the action "open_trade" with the reason "scenario"
    And the last run of "claude" holds a rejected action

  Scenario: A note is shown in every later run until it is deleted
    Given the agent "claude" saved the note "EUR_USD: long only after a daily close above 1.18" under the topic "plan"
    When the agent "claude" runs and does nothing
    Then the agent "claude" was shown "EUR_USD: long only after a daily close above 1.18"
    When the agent "claude" deletes its note
    And the agent "claude" runs and does nothing
    Then the agent "claude" was not shown "EUR_USD: long only after a daily close above 1.18"

  Scenario: Each agent sees only its own notes
    Given the agent "claude" saved the note "EUR_USD: long only after a daily close above 1.18" under the topic "plan"
    When the agent "openai" runs and does nothing
    Then the agent "openai" was not shown "EUR_USD: long only after a daily close above 1.18"
