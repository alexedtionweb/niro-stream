package flowjudge

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/alexedtionweb/niro-stream"
)

// Room simulates being in a live multi-agent voice call.
type Room struct {
	Name      string
	HumanName string // default "Alex"
	Human     Human
	// Pick chooses which agent speaks next. Required.
	Pick SpeakerPicker
	// Present is passed into each agent Input["present"] (optional roster).
	Present []string
	// MaxHumanTurns stops after this many human utterances (0 = until Human done).
	MaxHumanTurns int
	// PeerBeats inserts this many peer-continue turns after each human+reply pair.
	PeerBeats int
	// JudgeEachTurn runs the AI judge after every agent utterance (default: when WithJudge).
	JudgeEachTurn *bool
	// JudgeCall runs a final whole-transcript AI judge (default: when WithJudge).
	JudgeCall *bool
	MaxLatency time.Duration // optional infra gate only
}

// Human produces the next human utterance (scripted or AI).
type Human interface {
	Next(ctx context.Context, st RoomState) (text string, done bool, err error)
}

// ScriptedHuman plays fixed lines in order (like a rehearsal script).
type ScriptedHuman []string

// Next implements [Human].
func (h ScriptedHuman) Next(ctx context.Context, st RoomState) (string, bool, error) {
	if st.HumanTurns >= len(h) {
		return "", true, nil
	}
	return h[st.HumanTurns], false, nil
}

// AIHuman uses an LLM to improvise the next user line in the room.
type AIHuman struct {
	Provider niro.Provider
	Model    string
	Persona  string
	Options  niro.Options
	MaxLines int
}

// Next implements [Human].
func (h AIHuman) Next(ctx context.Context, st RoomState) (string, bool, error) {
	if h.MaxLines > 0 && st.HumanTurns >= h.MaxLines {
		return "", true, nil
	}
	if h.Provider == nil {
		return "", true, fmt.Errorf("AIHuman: nil provider")
	}
	persona := h.Persona
	if persona == "" {
		persona = "You are a human joining a live multi-agent voice meeting. Speak one short natural utterance at a time."
	}
	var b strings.Builder
	b.WriteString(persona)
	b.WriteString("\nReply with ONLY the next thing you say aloud (no quotes, no stage directions).")
	b.WriteString("\nIf the meeting should end, reply exactly: STOP\n\nTranscript:\n")
	for _, line := range st.Transcript {
		b.WriteString(line)
		b.WriteString("\n")
	}
	opts := h.Options
	if opts.MaxTokens == 0 {
		opts.MaxTokens = 40
	}
	if opts.ThinkingBudget == nil {
		z := 0
		opts.ThinkingBudget = &z
	}
	req := &niro.Request{
		Model:        h.Model,
		SystemPrompt: b.String(),
		Messages:     []niro.Message{niro.UserText("Say your next line.")},
		Options:      opts,
	}
	stream, err := h.Provider.Generate(ctx, req)
	if err != nil {
		return "", false, err
	}
	var out strings.Builder
	for stream.Next(ctx) {
		fr := stream.Frame()
		if fr.Kind == niro.KindText {
			out.WriteString(fr.Text)
		}
	}
	if err := stream.Err(); err != nil {
		return "", false, err
	}
	text := strings.TrimSpace(out.String())
	if strings.EqualFold(text, "STOP") || text == "" {
		return "", true, nil
	}
	return text, false, nil
}

// SpeakerPicker chooses the next agent id and whether this is a peer-continue beat.
type SpeakerPicker interface {
	Pick(ctx context.Context, st RoomState) (agentID string, peerContinue bool, err error)
}

// SpeakerPickerFunc adapts a function to [SpeakerPicker].
type SpeakerPickerFunc func(ctx context.Context, st RoomState) (agentID string, peerContinue bool, err error)

// Pick implements [SpeakerPicker].
func (f SpeakerPickerFunc) Pick(ctx context.Context, st RoomState) (string, bool, error) {
	return f(ctx, st)
}

// FixedPicker cycles agent ids; peer beats use ExpectPeer from room state.
func FixedPicker(agentIDs ...string) SpeakerPicker {
	return SpeakerPickerFunc(func(ctx context.Context, st RoomState) (string, bool, error) {
		if len(agentIDs) == 0 {
			return "", false, fmt.Errorf("FixedPicker: empty")
		}
		i := st.AgentTurns % len(agentIDs)
		return agentIDs[i], st.ExpectPeer, nil
	})
}

// RoomState is the live simulation snapshot.
type RoomState struct {
	Transcript  []string
	LastSpeaker string
	HumanTurns  int
	AgentTurns  int
	ExpectPeer  bool
	HumanName   string
}

// RoomReport holds per-turn and optional whole-call AI verdicts.
type RoomReport struct {
	Name       string
	Transcript []string
	Turns      []StepReport
	Call       *Verdict
}

// Passed is true when every turn passed and the optional call judge passed.
func (r RoomReport) Passed() bool {
	for _, t := range r.Turns {
		if !t.Passed() {
			return false
		}
	}
	if r.Call != nil && !r.Call.Pass {
		return false
	}
	return true
}

// String summarizes the room simulation.
func (r RoomReport) String() string {
	var b strings.Builder
	status := "PASS"
	if !r.Passed() {
		status = "FAIL"
	}
	fmt.Fprintf(&b, "%s room=%s turns=%d\n", status, r.Name, len(r.Turns))
	for _, t := range r.Turns {
		st := "PASS"
		if !t.Passed() {
			st = "FAIL"
		}
		fmt.Fprintf(&b, "  %s %s lat=%s", st, t.Name, t.Latency.Round(time.Millisecond))
		if t.Judge != nil {
			fmt.Fprintf(&b, " judge=%d %q", t.Judge.Score, t.Judge.Summary)
		}
		fmt.Fprintf(&b, " text=%q\n", truncate(t.Text, 100))
		for _, f := range t.Failures {
			fmt.Fprintf(&b, "    - %s: %s\n", f.Check, f.Detail)
		}
		if t.Judge != nil {
			for _, issue := range t.Judge.Issues {
				fmt.Fprintf(&b, "    - judge: %s\n", issue)
			}
		}
	}
	if r.Call != nil {
		fmt.Fprintf(&b, "  CALL judge=%v score=%d %q\n", r.Call.Pass, r.Call.Score, r.Call.Summary)
		for _, issue := range r.Call.Issues {
			fmt.Fprintf(&b, "    - %s\n", issue)
		}
	}
	return b.String()
}

// Simulate runs a room conversation like a live voice call and AI-judges it.
func (h *Harness) Simulate(ctx context.Context, room Room) (RoomReport, error) {
	if h == nil {
		return RoomReport{}, fmt.Errorf("flowjudge: nil harness")
	}
	if room.Human == nil {
		return RoomReport{}, fmt.Errorf("flowjudge: room.Human required")
	}
	if room.Pick == nil {
		return RoomReport{}, fmt.Errorf("flowjudge: room.Pick required")
	}
	if h.agents == nil {
		return RoomReport{}, fmt.Errorf("flowjudge: AgentRunner required for Simulate")
	}
	humanName := room.HumanName
	if humanName == "" {
		humanName = "Alex"
	}

	judgeEach := h.wantsJudge()
	if room.JudgeEachTurn != nil {
		judgeEach = *room.JudgeEachTurn
	}
	judgeCall := h.wantsJudge()
	if room.JudgeCall != nil {
		judgeCall = *room.JudgeCall
	}

	rep := RoomReport{Name: room.Name}
	st := RoomState{HumanName: humanName}
	var historyMsgs []niro.Message

	for {
		if room.MaxHumanTurns > 0 && st.HumanTurns >= room.MaxHumanTurns {
			break
		}
		line, done, err := room.Human.Next(ctx, st)
		if err != nil {
			return rep, err
		}
		if done {
			break
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		humanLine := humanName + ": " + line
		st.Transcript = append(st.Transcript, humanLine)
		historyMsgs = append(historyMsgs, niro.UserText(line))
		st.HumanTurns++
		st.ExpectPeer = false

		agentID, _, err := room.Pick.Pick(ctx, st)
		if err != nil {
			return rep, err
		}
		turnRep, err := h.roomAgentTurn(ctx, room, &st, &historyMsgs, agentID, line, false, judgeEach)
		if err != nil {
			return rep, err
		}
		rep.Turns = append(rep.Turns, turnRep)

		for i := 0; i < room.PeerBeats; i++ {
			st.ExpectPeer = true
			peerID, _, err := room.Pick.Pick(ctx, st)
			if err != nil {
				return rep, err
			}
			turnRep, err := h.roomAgentTurn(ctx, room, &st, &historyMsgs, peerID, "", true, judgeEach)
			if err != nil {
				return rep, err
			}
			rep.Turns = append(rep.Turns, turnRep)
		}
	}

	rep.Transcript = append([]string(nil), st.Transcript...)
	if judgeCall {
		v, err := h.JudgeCall(ctx, st.Transcript)
		if err != nil {
			return rep, err
		}
		rep.Call = &v
	}
	return rep, nil
}

func (h *Harness) roomAgentTurn(
	ctx context.Context,
	room Room,
	st *RoomState,
	historyMsgs *[]niro.Message,
	agentID string,
	transcript string,
	peer bool,
	judgeEach bool,
) (StepReport, error) {
	present := append([]string(nil), room.Present...)
	input := map[string]any{
		"speaker": st.HumanName,
		"present": present,
		"pool":    present,
	}
	mode := "human"
	if peer {
		mode = "peer"
		input["transcript"] = ""
	} else {
		input["transcript"] = transcript
	}

	t0 := time.Now()
	turn, err := h.agents.RunTurn(ctx, agentID, input, append([]niro.Message(nil), (*historyMsgs)...))
	if err != nil {
		return StepReport{}, err
	}
	lat := turn.Latency
	if lat == 0 {
		lat = time.Since(t0)
	}
	text := strings.TrimSpace(turn.Text)
	label := agentID
	if i := strings.LastIndex(agentID, "/"); i >= 0 {
		label = agentID[i+1:]
	}
	spoken := Spoken(text)
	agentLine := label + ": " + spoken
	st.Transcript = append(st.Transcript, agentLine)
	*historyMsgs = append(*historyMsgs, niro.AssistantText(spoken))
	st.LastSpeaker = agentID
	st.AgentTurns++

	sr := StepReport{
		Name:    fmt.Sprintf("%s/%s", mode, label),
		Agent:   agentID,
		Text:    text,
		Latency: lat,
	}
	for _, c := range InfraDefaults() {
		sr.Failures = append(sr.Failures, c(StepResult{Text: text, Latency: lat})...)
	}
	if room.MaxLatency > 0 && lat > room.MaxLatency {
		sr.Failures = append(sr.Failures, Failure{Check: "latency", Detail: lat.String() + " > " + room.MaxLatency.String()})
	}
	if judgeEach {
		prior := st.Transcript[:len(st.Transcript)-1]
		v, jerr := h.JudgeTurn(ctx, mode, label, spoken, prior)
		if jerr != nil {
			return sr, jerr
		}
		sr.Judge = &v
		if !v.Pass {
			sr.Failures = append(sr.Failures, Failure{Check: "ai_judge", Detail: v.Summary})
		}
	}
	return sr, nil
}
