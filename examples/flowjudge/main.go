// Command flowjudge simulates a live multi-agent voice room and AI-judges it.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/alexedtionweb/niro-stream"
	"github.com/alexedtionweb/niro-stream/plugin/flowjudge"
)

func main() {
	ctx := context.Background()
	zero := 0

	agents := mockAgents()
	judge := mockJudge()

	h := flowjudge.New(judge,
		flowjudge.WithModel("mock-judge"),
		flowjudge.WithOptions(niro.Options{MaxTokens: 180, ThinkingBudget: &zero}),
		flowjudge.WithAgentRunner(agents),
		flowjudge.WithJudge(flowjudge.JudgeConfig{Rubric: flowjudge.VoiceRoomRubric}),
	)

	if key := os.Getenv("OPENROUTER_API_KEY"); key != "" {
		fmt.Fprintln(os.Stderr, "note: wire a live OpenRouter provider for agents+judge to exercise real desks")
	}

	rep, err := h.Simulate(ctx, flowjudge.Room{
		Name:      "virtual-room-sim",
		HumanName: "Alex",
		Human: flowjudge.ScriptedHuman{
			"Hey Julia, let's speak English.",
			"Bring everyone in.",
		},
		Pick:       flowjudge.FixedPicker("agent/Julia", "agent/sarah"),
		Present:    []string{"Julia", "Sarah", "Luciene", "Vitória"},
		PeerBeats:  1,
		MaxLatency: 2 * time.Second,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fmt.Print(rep.String())
	if !rep.Passed() {
		os.Exit(1)
	}
}

func mockAgents() flowjudge.AgentRunner {
	var n int
	return flowjudge.AgentRunnerFunc(func(ctx context.Context, agentID string, input map[string]any, history []niro.Message) (flowjudge.AgentTurn, error) {
		n++
		tr, _ := input["transcript"].(string)
		switch {
		case n == 1:
			return flowjudge.AgentTurn{Text: "[warm] Alex, English works — fire away.", Latency: 10 * time.Millisecond}, nil
		case strings.TrimSpace(tr) == "":
			return flowjudge.AgentTurn{Text: "[curious] Luciene, can checkout drop one step without hurting trust?", Latency: 12 * time.Millisecond}, nil
		default:
			return flowjudge.AgentTurn{Text: "[warm] On it — looping Sarah and Luciene in now.", Latency: 11 * time.Millisecond}, nil
		}
	})
}

func mockJudge() niro.Provider {
	return niro.ProviderFunc(func(ctx context.Context, req *niro.Request) (*niro.Stream, error) {
		s, em := niro.NewStream(2)
		go func() {
			defer em.Close()
			_ = em.Emit(ctx, niro.TextFrame(`{"pass":true,"score":8,"issues":[],"summary":"natural voice turn"}`))
		}()
		return s, nil
	})
}
