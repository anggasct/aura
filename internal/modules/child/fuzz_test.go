package child

import "testing"

func FuzzParseSpawnArgs(f *testing.F) {
	f.Add(`{"task":"summarize","tools":["search"],"budget_tokens":100}`)
	f.Add(`{}`)
	f.Add(`not json`)
	f.Add(`{"task":"","tools":["spawn_child"]}`)
	f.Fuzz(func(t *testing.T, text string) {
		args, err := ParseSpawnArgs([]byte(text))
		if err != nil {
			return
		}
		if args.Task == "" {
			t.Fatalf("parsed args carry an empty task: %+v", args)
		}
		for _, toolName := range args.Tools {
			if toolName == "" {
				t.Fatalf("parsed args carry an empty tool: %+v", args)
			}
		}
		if args.BudgetTokens < 0 || args.BudgetCost < 0 || args.BudgetTools < 0 {
			t.Fatalf("parsed args carry a negative budget: %+v", args)
		}
	})
}
