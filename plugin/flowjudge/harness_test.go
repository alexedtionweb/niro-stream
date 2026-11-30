package flowjudge_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alexedtionweb/niro-stream"
	"github.com/alexedtionweb/niro-stream/plugin/flowjudge"
)

func TestSimulateRoomAIJudge(t *testing.T) {
	t.Parallel()

	// Provider serves dual duty: unused for agents (runner is mocked), used as judge.
	var judgeCalls int
	judge := niro.ProviderFunc(func(ctx context.Context, req *niro.Request) (*niro.Stream, error) {
		judgeCalls++
		s, em := niro.NewStream(2)
		go func() {
			defer em.Close()
			var user strings.Builder
			for _, m := range req.Messages {
				for _, p := range m.Parts {
					if p.Kind == niro.KindText {
						user.WriteString(p.Text)
					}
				}
			}
			blob := req.SystemPrompt + "\n" + user.String()
			switch {
			case strings.Contains(blob, `who=["agent/`):
				_ = em.Emit(ctx, niro.TextFrame(`{"pass":false,"score":2,"issues":["tool/id leak"],"summary":"leaked ids"}`))
			case strings.Contains(blob, "FULL call") || strings.Contains(strings.ToLower(blob), "full transcript"):
				_ = em.Emit(ctx, niro.TextFrame(`{"pass":false,"score":3,"issues":["leak in call"],"summary":"call has leak"}`))
			default:
				_ = em.Emit(ctx, niro.TextFrame(`{"pass":true,"score":8,"issues":[],"summary":"natural"}`))
			}
		}()
		return s, nil
	})

	var agentN int
	runner := flowjudge.AgentRunnerFunc(func(ctx context.Context, agentID string, input map[string]any, history []niro.Message) (flowjudge.AgentTurn, error) {
		agentN++
		tr, _ := input["transcript"].(string)
		switch {
		case agentN == 1 && tr != "":
			return flowjudge.AgentTurn{
				Text:    "[warm] Alex, English works — fire away.",
				Latency: 8 * time.Millisecond,
			}, nil
		case strings.TrimSpace(tr) == "":
			return flowjudge.AgentTurn{
				Text:    "[curious] Luciene, can we thin checkout without hurting trust?",
				Latency: 9 * time.Millisecond,
			}, nil
		default:
			return flowjudge.AgentTurn{
				Text:    `[playful] Tout le monde est invité, who=["agent/sarah"]`,
				Latency: 11 * time.Millisecond,
			}, nil
		}
	})

	h := flowjudge.New(judge,
		flowjudge.WithModel("mock-judge"),
		flowjudge.WithAgentRunner(runner),
		flowjudge.WithJudge(flowjudge.JudgeConfig{Rubric: flowjudge.VoiceRoomRubric}),
	)

	rep, err := h.Simulate(context.Background(), flowjudge.Room{
		Name:      "virtual-room-sim",
		HumanName: "Alex",
		Human: flowjudge.ScriptedHuman{
			"Hey Julia, let's speak English.",
			"Bring everyone in.",
		},
		Pick:      flowjudge.FixedPicker("agent/Julia", "agent/sarah"),
		Present:   []string{"Julia", "Sarah", "Luciene"},
		PeerBeats: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if judgeCalls < 3 {
		t.Fatalf("expected AI judge calls, got %d", judgeCalls)
	}
	if len(rep.Turns) != 4 { // 2 human replies + 2 peer beats
		t.Fatalf("turns=%d want 4 report=\n%s", len(rep.Turns), rep.String())
	}
	if !rep.Turns[0].Passed() {
		t.Fatalf("first greet should pass AI judge: %v", rep.Turns[0].Failures)
	}
	if rep.Turns[0].Judge == nil || !rep.Turns[0].Judge.Pass {
		t.Fatal("expected judge verdict on first turn")
	}
	// Second human reply leaks who=/agent/
	if rep.Turns[2].Passed() {
		t.Fatalf("leak turn should fail AI judge: %s", rep.String())
	}
	if rep.Passed() {
		t.Fatal("room should fail overall")
	}
	if !strings.Contains(rep.String(), "FAIL") {
		t.Fatalf("report=%s", rep.String())
	}
}

func TestRunWithAIJudge(t *testing.T) {
	t.Parallel()
	var n int
	mock := niro.ProviderFunc(func(ctx context.Context, req *niro.Request) (*niro.Stream, error) {
		n++
		s, em := niro.NewStream(2)
		go func() {
			defer em.Close()
			// Odd calls = agent text; even = judge JSON (WithJudge uses same provider).
			if n%2 == 1 {
				_ = em.Emit(ctx, niro.TextFrame("[warm] Alex, let's keep it short."))
				return
			}
			_ = em.Emit(ctx, niro.TextFrame(`{"pass":true,"score":9,"issues":[],"summary":"ok"}`))
		}()
		return s, nil
	})

	h := flowjudge.New(mock,
		flowjudge.WithModel("mock"),
		flowjudge.WithJudge(flowjudge.JudgeConfig{Rubric: flowjudge.VoiceRoomRubric}),
	)
	rep, err := h.Run(context.Background(), flowjudge.Flow{
		Name: "raw+judge",
		Steps: []flowjudge.Step{{
			Name:          "greet",
			As:            "Julia",
			System:        "You are Julia.",
			User:          "hi",
			HistoryAppend: "Alex: hi",
			MaxLatency:    time.Second,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Passed() {
		t.Fatalf("%s", rep.String())
	}
	if rep.Steps[0].Judge == nil || rep.Steps[0].Judge.Score != 9 {
		t.Fatalf("judge=%+v", rep.Steps[0].Judge)
	}
}

func TestInfraDefaultsOnly(t *testing.T) {
	t.Parallel()
	mock := niro.ProviderFunc(func(ctx context.Context, req *niro.Request) (*niro.Stream, error) {
		s, em := niro.NewStream(2)
		go func() {
			defer em.Close()
			_ = em.Emit(ctx, niro.TextFrame(""))
		}()
		return s, nil
	})
	h := flowjudge.New(mock, flowjudge.WithModel("mock"))
	rep, err := h.Run(context.Background(), flowjudge.Flow{
		Name:  "empty",
		Steps: []flowjudge.Step{{Name: "x", System: "x", User: "y"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Passed() {
		t.Fatal("empty should fail infra")
	}
}

func TestAgentRunnerPath(t *testing.T) {
	t.Parallel()
	runner := flowjudge.AgentRunnerFunc(func(ctx context.Context, agentID string, input map[string]any, history []niro.Message) (flowjudge.AgentTurn, error) {
		if agentID != "agent/sarah" {
			t.Fatalf("agent=%s", agentID)
		}
		return flowjudge.AgentTurn{
			Text:    "[curious] Luciene, can we ship a thinner checkout?",
			Latency: 12 * time.Millisecond,
		}, nil
	})
	h := flowjudge.New(nil, flowjudge.WithAgentRunner(runner))
	rep, err := h.Run(context.Background(), flowjudge.Flow{
		Name: "adsl-shaped",
		Steps: []flowjudge.Step{{
			Name:          "design",
			Agent:         "agent/sarah",
			Input:         map[string]any{"transcript": "Simplify checkout"},
			HistoryAppend: "Alex: Simplify checkout",
			As:            "Sarah",
			SkipJudge:     true,
			MaxLatency:    100 * time.Millisecond,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Passed() {
		t.Fatalf("%s", rep.String())
	}
}
