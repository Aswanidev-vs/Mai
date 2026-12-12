package main

import "testing"

func TestActionParserMessageForms(t *testing.T) {
	parser := NewActionParser()

	tests := []struct {
		name    string
		input   string
		contact string
		app     string
		text    string
	}{
		{
			name:    "placeholder body asks for text",
			input:   "send a message to Priya in whatsapp",
			contact: "Priya",
			app:     "whatsapp",
			text:    "",
		},
		{
			name:    "inline body keeps case",
			input:   "send Hello World to mom in whatsapp",
			contact: "mom",
			app:     "whatsapp",
			text:    "Hello World",
		},
		{
			name:    "saying body keeps case",
			input:   "send a message to John on whatsapp saying Hello There",
			contact: "John",
			app:     "whatsapp",
			text:    "Hello There",
		},
		{
			name:    "tell form",
			input:   "tell Ravi on whatsapp Hello There",
			contact: "Ravi",
			app:     "whatsapp",
			text:    "Hello There",
		},
		{
			name:    "message form",
			input:   "message Priya in whatsapp Hello There",
			contact: "Priya",
			app:     "whatsapp",
			text:    "Hello There",
		},
		{
			name:    "find and tell form",
			input:   "find John on whatsapp and tell him Hello There",
			contact: "John",
			app:     "whatsapp",
			text:    "Hello There",
		},
		{
			name:    "via form",
			input:   "send hello to mom via whatsapp",
			contact: "mom",
			app:     "whatsapp",
			text:    "hello",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			action := parser.ParseFromAnywhere(tc.input)
			if action.Type != ActionSendMsg {
				t.Fatalf("expected ActionSendMsg, got %s", action.Type)
			}
			if got := action.Params["contact"]; got != tc.contact {
				t.Fatalf("contact = %v, want %q", got, tc.contact)
			}
			if got := action.Params["app"]; got != tc.app {
				t.Fatalf("app = %v, want %q", got, tc.app)
			}
			if got, _ := action.Params["text"].(string); got != tc.text {
				t.Fatalf("text = %q, want %q", got, tc.text)
			}
		})
	}
}

// TestActionParserCapturesRecipientFromInput is the regression guard against a
// hardcoded/default recipient. Every case uses a different name or number and
// asserts that the parser returns exactly that value.
func TestActionParserCapturesRecipientFromInput(t *testing.T) {
	parser := NewActionParser()

	tests := []struct {
		input   string
		contact string
		text    string
	}{
		{
			input:   "send hello to mom in whatsapp",
			contact: "mom",
			text:    "hello",
		},
		{
			input:   "send a message to Priya on whatsapp saying see you tomorrow",
			contact: "Priya",
			text:    "see you tomorrow",
		},
		{
			input:   "tell John on whatsapp I am running late",
			contact: "John",
			text:    "I am running late",
		},
		{
			input:   "send hello to +1 555 123 4567 on whatsapp",
			contact: "+1 555 123 4567",
			text:    "hello",
		},
		{
			input:   "send running late to 9876543210 via whatsapp",
			contact: "9876543210",
			text:    "running late",
		},
	}

	for _, tc := range tests {
		t.Run(tc.contact, func(t *testing.T) {
			action := parser.ParseFromAnywhere(tc.input)
			if action.Type != ActionSendMsg {
				t.Fatalf("%q: expected ActionSendMsg, got %s", tc.input, action.Type)
			}
			if got, _ := action.Params["contact"].(string); got != tc.contact {
				t.Fatalf("%q: contact = %q, want %q", tc.input, got, tc.contact)
			}
			if got, _ := action.Params["text"].(string); got != tc.text {
				t.Fatalf("%q: text = %q, want %q", tc.input, got, tc.text)
			}
		})
	}
}

func TestActionParserDoesNotInventRecipient(t *testing.T) {
	parser := NewActionParser()
	for _, input := range []string{
		"send hello to whatsapp",
		"message whatsapp hello",
	} {
		action := parser.ParseFromAnywhere(input)
		if action.Type == ActionSendMsg {
			contact, _ := action.Params["contact"].(string)
			if contact == "" {
				t.Fatalf("%q parsed as a send with no recipient: %+v", input, action)
			}
		}
	}
}

// TestActionParserNoStartupSideEffects documents and enforces that constructing
// the parser/executor, or processing empty input, cannot start automation. The
// executor is given a nil Automation on purpose: if it tried to prepare or send
// anything this test would panic instead of touching WhatsApp.
func TestActionParserNoStartupSideEffects(t *testing.T) {
	parser := NewActionParser()
	for _, input := range []string{"", "   ", "\n"} {
		if got := parser.Parse(input); got.Type != ActionNone {
			t.Fatalf("Parse(%q) = %s, want no action", input, got.Type)
		}
		if got := parser.ParseFromAnywhere(input); got.Type != ActionNone {
			t.Fatalf("ParseFromAnywhere(%q) = %s, want no action", input, got.Type)
		}
	}

	executor := NewActionExecutor(nil)
	if executor.pending != nil {
		t.Fatal("a new executor must not have a pending message")
	}
	executed, feedback, err := executor.ParseAndExecute("")
	if err != nil {
		t.Fatalf("empty input returned an error: %v", err)
	}
	if executed || feedback != "" {
		t.Fatalf("empty input must not execute an action (executed=%v feedback=%q)", executed, feedback)
	}
}

func TestPlaceholderMessages(t *testing.T) {
	for _, text := range []string{"", "  ", "a message", "message", "text", "msg", "something", "Message."} {
		if !isPlaceholderMessage(text) {
			t.Fatalf("expected %q to be a placeholder", text)
		}
	}
	for _, text := range []string{"hello", "Hello World", "something happened", "a message about lunch"} {
		if isPlaceholderMessage(text) {
			t.Fatalf("expected %q to be a real message", text)
		}
	}
}

func TestConfirmationPhrases(t *testing.T) {
	for _, text := range []string{"yes", "Yes, please", "ok", "okay", "send", "send it", "go ahead", "confirm"} {
		if !isAffirmative(text) {
			t.Fatalf("expected %q to be affirmative", text)
		}
	}
	for _, text := range []string{"no", "nope", "cancel", "stop", "don't send", "do not send", "never mind"} {
		if !isNegative(text) {
			t.Fatalf("expected %q to be negative", text)
		}
	}
	if isAffirmative("send a message to Priya") {
		t.Fatal("a new command must not confirm a pending send")
	}
}

func TestConfirmationNegationWins(t *testing.T) {
	for _, text := range []string{
		"yes, don't send",
		"ok don't send",
		"yes cancel",
		"no thanks",
		"nope",
		"don't send",
		"do not send",
		"discard it",
		"never mind",
	} {
		if got := parseConfirmation(text); got != confirmationCancel {
			t.Fatalf("parseConfirmation(%q) = %v, want cancel", text, got)
		}
	}

	for _, text := range []string{"yes", "Yes, please", "ok", "okay", "send", "send it", "go ahead", "confirm"} {
		if got := parseConfirmation(text); got != confirmationSend {
			t.Fatalf("parseConfirmation(%q) = %v, want send", text, got)
		}
	}

	if got := parseConfirmation("maybe later"); got != confirmationUnknown {
		t.Fatalf("parseConfirmation(%q) = %v, want unknown", "maybe later", got)
	}
	if isAffirmative("yes, don't send") {
		t.Fatal("negation must override an affirmative prefix")
	}
}

func TestCancelPhrasesDuringMessageCollection(t *testing.T) {
	for _, text := range []string{"nope", "don't send", "do not send", "discard", "no thanks", "never mind"} {
		if !isCancelPhrase(text) {
			t.Fatalf("expected %q to cancel message collection", text)
		}
	}
	if isCancelPhrase("Noah") {
		t.Fatal("a contact name must not be treated as a cancellation")
	}
}

func TestSplitSentencesSplitsThen(t *testing.T) {
	got := splitSentences("open chrome then play music")
	want := []string{"open chrome", "play music"}
	if len(got) != len(want) {
		t.Fatalf("splitSentences() = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("splitSentences() = %#v, want %#v", got, want)
		}
	}

	got = splitSentences("Open chrome. Then play music.")
	want = []string{"Open chrome.", "play music."}
	if len(got) != len(want) {
		t.Fatalf("splitSentences() = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("splitSentences() = %#v, want %#v", got, want)
		}
	}
}

func TestParseFromAnywhereSplitsThenCommands(t *testing.T) {
	parser := NewActionParser()
	action := parser.ParseFromAnywhere("open notepad then open chrome")
	if action.Type != ActionOpenApp {
		t.Fatalf("expected ActionOpenApp, got %s", action.Type)
	}
	if got := action.Params["name"]; got != "chrome" {
		t.Fatalf("name = %v, want chrome", got)
	}

	action = parser.ParseFromAnywhere("open chrome then play music on youtube")
	if action.Type != ActionPlayMedia {
		t.Fatalf("expected ActionPlayMedia, got %s", action.Type)
	}
	if got := action.Params["query"]; got != "music" {
		t.Fatalf("query = %v, want music", got)
	}
}

func TestTypeTextKeepsConjunctions(t *testing.T) {
	parser := NewActionParser()
	for _, text := range []string{"hello and goodbye", "hello then goodbye"} {
		action := parser.ParseFromAnywhere("type " + text)
		if action.Type != ActionTypeText {
			t.Fatalf("%q: expected ActionTypeText, got %s", text, action.Type)
		}
		if got := action.Params["text"]; got != text {
			t.Fatalf("%q: text = %q, want %q", text, got, text)
		}
	}

	action := parser.Parse("type hello.")
	if action.Type != ActionTypeText {
		t.Fatalf("expected ActionTypeText, got %s", action.Type)
	}
	if got := action.Params["text"]; got != "hello." {
		t.Fatalf("text = %q, want %q", got, "hello.")
	}
}

func TestActionParserCompanionGestures(t *testing.T) {
	parser := NewActionParser()

	tests := []struct {
		name   string
		input  string
		action string // raw captured gesture (normalised at Execute time)
	}{
		{name: "bare jump", input: "jump", action: "jump"},
		{name: "jump with punctuation", input: "Jump!", action: "Jump"},
		{name: "please wave", input: "please wave", action: "wave"},
		{name: "mai prefix", input: "Mai, spin", action: "spin"},
		{name: "do a backflip", input: "do a backflip", action: "backflip"},
		{name: "do a flip synonym", input: "do a flip", action: "flip"},
		{name: "back flip spaced", input: "do a back flip", action: "back flip"},
		{name: "twirl synonym", input: "twirl", action: "twirl"},
		{name: "take a bow", input: "take a bow", action: "bow"},
		{name: "bow for me", input: "bow for me", action: "bow"},
		{name: "wave to me", input: "wave to me", action: "wave"},
		{name: "clap", input: "clap", action: "clap"},
		{name: "walk", input: "walk", action: "walk"},
		{name: "run", input: "run", action: "run"},
		{name: "dance", input: "dance", action: "dance"},
		{name: "do a dance", input: "do a dance", action: "dance"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			action := parser.Parse(tc.input)
			if action.Type != ActionCompanion {
				t.Fatalf("%q: expected ActionCompanion, got %s (%v)", tc.input, action.Type, action.Params)
			}
			if got, _ := action.Params["action"].(string); got != tc.action {
				t.Fatalf("%q: captured action = %q, want %q", tc.input, got, tc.action)
			}
			if action.RequiresConfirm {
				t.Fatalf("%q: a gesture must not require confirmation", tc.input)
			}
		})
	}

	// A gesture named in a later clause of a multi-sentence utterance still
	// parses via ParseFromAnywhere.
	action := parser.ParseFromAnywhere("Hey there. Jump.")
	if action.Type != ActionCompanion {
		t.Fatalf("ParseFromAnywhere(%q) = %s, want ActionCompanion", "Hey there. Jump.", action.Type)
	}
}

// TestCompanionGesturesDoNotSwallowConversation pins the conservative
// anchoring: gestures embedded in ordinary speech stay conversation.
func TestCompanionGesturesDoNotSwallowConversation(t *testing.T) {
	parser := NewActionParser()

	for _, input := range []string{
		"run the installer",
		"walk to the store please",
		"I love to dance",
		"let's dance tonight",
		"wave your hands in the air",
		"jump over the lazy dog",
		"she can spin a web",
	} {
		if action := parser.ParseFromAnywhere(input); action.Type == ActionCompanion {
			t.Fatalf("%q parsed as a companion gesture, want conversation fallthrough", input)
		}
	}

	// Body-carrying commands keep ownership of the word after them.
	if action := parser.Parse("type dance"); action.Type != ActionTypeText {
		t.Fatalf("%q = %s, want ActionTypeText", "type dance", action.Type)
	}
}

func TestCompanionActionExecutionPublishesGesture(t *testing.T) {
	// Nil Automation on purpose: a gesture must never touch the OS layer.
	executor := NewActionExecutor(nil)
	var published []string
	executor.SetCompanionActionPublisher(func(action string) {
		published = append(published, action)
	})

	tests := []struct {
		input    string
		gesture  string
		feedback string
	}{
		{input: "jump", gesture: "jump", feedback: "Jumping!"},
		{input: "do a flip", gesture: "backflip", feedback: "Flipping!"},
		{input: "twirl", gesture: "spin", feedback: "Spinning!"},
		{input: "take a bow", gesture: "bow", feedback: "Bowing!"},
		{input: "please wave", gesture: "wave", feedback: "Waving!"},
	}

	for _, tc := range tests {
		published = nil
		executed, feedback, err := executor.ParseAndExecute(tc.input)
		if err != nil {
			t.Fatalf("%q: ParseAndExecute error: %v", tc.input, err)
		}
		if !executed {
			t.Fatalf("%q: not executed", tc.input)
		}
		if feedback != tc.feedback {
			t.Fatalf("%q: feedback = %q, want %q", tc.input, feedback, tc.feedback)
		}
		if len(published) != 1 || published[0] != tc.gesture {
			t.Fatalf("%q: published = %v, want [%s]", tc.input, published, tc.gesture)
		}
	}

	// An unknown gesture reaching Execute directly is an error, never a
	// publish of an unvalidated string to the renderers.
	published = nil
	if _, err := executor.Execute(Action{
		Type:   ActionCompanion,
		Params: map[string]interface{}{"action": "fly"},
	}); err == nil {
		t.Fatal("Execute(companion fly) succeeded, want error for unknown gesture")
	}
	if len(published) != 0 {
		t.Fatalf("unknown gesture published %v, want nothing", published)
	}

	// With no publisher wired (no companion bus), execution still
	// acknowledges vocally instead of failing.
	unwired := NewActionExecutor(nil)
	executed, feedback, err := unwired.ParseAndExecute("clap")
	if err != nil || !executed || feedback != "Clapping!" {
		t.Fatalf("unwired clap: executed=%v feedback=%q err=%v, want vocal acknowledgement only", executed, feedback, err)
	}
}

func TestMessageBodyKeepsTrailingPunctuation(t *testing.T) {
	parser := NewActionParser()

	tests := []struct {
		input string
		text  string
	}{
		{"send a message to John on whatsapp saying Hello.", "Hello."},
		{"tell Ravi on whatsapp See you tomorrow?", "See you tomorrow?"},
		{"message Priya in whatsapp Hello!", "Hello!"},
		{"tell Ravi on whatsapp Hello...", "Hello..."},
		{"send hello to mom in whatsapp.", "hello"},
		{"send hello to mom in whatsapp!", "hello"},
	}

	for _, tc := range tests {
		t.Run(tc.input, func(t *testing.T) {
			action := parser.Parse(tc.input)
			if action.Type != ActionSendMsg {
				t.Fatalf("expected ActionSendMsg, got %s", action.Type)
			}
			if got := action.Params["text"]; got != tc.text {
				t.Fatalf("text = %q, want %q", got, tc.text)
			}
		})
	}
}
