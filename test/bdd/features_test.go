// Package bdd holds the behaviour tests of the program: the feature files in
// features/ describe, in plain English, when the program enters and exits a
// trade and which limits apply, and this package runs them.
//
// The scenarios run the real strategies, the real rule-based bot and the real
// agent service. Two things are simulated: the broker (see market_test.go)
// and the AI model (see agent_test.go).
//
//	go test ./test/bdd/            run every scenario
//	go test ./test/bdd/ -v         and print them as they run
//	BDD_TAGS=@postgres go test ./test/bdd/ -v    only the scenarios with a tag
package bdd

import (
	"context"
	"os"
	"testing"

	"github.com/cucumber/godog"
)

func TestFeatures(t *testing.T) {
	suite := godog.TestSuite{
		ScenarioInitializer: initializeScenario,
		Options: &godog.Options{
			Format: "pretty", Paths: []string{"features"}, TestingT: t, Strict: true, Tags: os.Getenv("BDD_TAGS"),
		},
	}
	if suite.Run() != 0 {
		t.Fatal("at least one scenario failed")
	}
}

func initializeScenario(sc *godog.ScenarioContext) {
	s := &steps{}
	sc.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
		dir, err := os.MkdirTemp("", "trading-agent-bdd-")
		if err != nil {
			return ctx, err
		}
		s.world = newWorld(dir)
		return ctx, nil
	})
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		for _, f := range s.cleanup {
			f()
		}
		return ctx, os.RemoveAll(s.dir)
	})
	s.register(sc)
}
