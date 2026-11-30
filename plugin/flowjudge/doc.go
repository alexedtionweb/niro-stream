// Package flowjudge validates multi-agent voice flows by simulating a live room
// and judging turns with an LLM — not hardcoded word lists.
//
// Typical use (ADSL desks):
//
//	h := flowjudge.New(llm,
//	    flowjudge.WithAgentRunner(adsl.FlowJudgeRunner(rt)),
//	    flowjudge.WithJudge(flowjudge.JudgeConfig{Rubric: flowjudge.VoiceRoomRubric}),
//	)
//	rep, err := h.Simulate(ctx, flowjudge.Room{
//	    Human: flowjudge.ScriptedHuman{"Hey Julia, let's speak English.", "Bring everyone."},
//	    Pick:  flowjudge.FixedPicker("agent/Julia", "agent/sarah"),
//	})
//
// [Harness.Run] still supports scripted steps. Quality defaults to the AI judge
// when [WithJudge] is set; optional mechanical [Check]s are only for infra
// (empty reply, latency), not product language rules.
package flowjudge
