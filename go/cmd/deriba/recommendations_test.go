package main

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"deriba/internal/assistant"
	"deriba/internal/card"
	"deriba/internal/paths"
	"deriba/internal/repair"
	"deriba/internal/system/fakemac"
)

func openTestDesk(t *testing.T, home string) *repairDesk {
	t.Helper()
	environment := func(name string) string { return map[string]string{"HOME": home}[name] }
	invocation := &invocation{
		environment: environment, stdin: strings.NewReader(""), stdout: io.Discard, stderr: io.Discard,
		paths: paths.Resolve(environment, home, ""),
	}
	desk, err := openRepairDesk(context.Background(), invocation)
	if err != nil {
		t.Fatal(err)
	}
	return desk
}

func TestTheCardShowsTheAdviceOfAnLLM(t *testing.T) {
	home := t.TempDir()
	mac := &fakemac.Mac{ProviderIsDown: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{choice: assistant.Choice{Answer: "Your provider fails every evening. Send them the report.", Action: assistant.ActionReport}}
	useAssistants(t, fake)
	desk := openTestDesk(t, home)
	for range 2 {
		err := desk.recommend(context.Background())
		if err != nil {
			t.Fatal(err)
		}
	}
	if fake.questions != 1 || fake.request.Case.Text != questionAboutProblem {
		t.Errorf("%d questions, the last one is %q", fake.questions, fake.request.Case.Text)
	}
	requireContains(t, runCLI(t, home).stdout, fake.choice.Answer)
	mac.ProviderIsDown = false
	if result := runCLI(t, home); strings.Contains(result.stdout, fake.choice.Answer) {
		t.Errorf("the advice stays after the problem: %s", result.stdout)
	}
}

func TestTheAdviceCostsOneQuestionPerProblem(t *testing.T) {
	home := t.TempDir()
	mac := &fakemac.Mac{IsStuck: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{choice: assistant.Choice{Answer: "Look at your router.", Action: assistant.ActionNone}}
	useAssistants(t, fake)
	desk := openTestDesk(t, home)
	// The user prohibits the repair after the start of the recorder. The card then does not have a button.
	requireSuccess(t, runCLI(t, home, "ask", "never restart the wifi"))
	for range 3 {
		for _, isStuck := range []bool{true, false} {
			mac.IsStuck, mac.ProviderIsDown = isStuck, !isStuck
			if err := desk.recommend(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
	}
	if fake.questions != 2 {
		t.Errorf("Deriba asked %d questions about two problems that alternate", fake.questions)
	}
}

func TestAFailedQuestionWaitsAnHour(t *testing.T) {
	home := t.TempDir()
	useFakeMac(t, &fakemac.Mac{ProviderIsDown: true}, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{err: assistant.ErrBroken}
	useAssistants(t, fake)
	desk := openTestDesk(t, home)
	if err := desk.recommend(context.Background()); !errors.Is(err, assistant.ErrBroken) {
		t.Errorf("got the error %v, want the reason for the log", err)
	}
	if err := desk.recommend(context.Background()); err != nil || fake.questions != 1 {
		t.Errorf("got the error %v and %d questions, want one question", err, fake.questions)
	}
	requireContains(t, runCLI(t, home).stdout, "Your Mac and your router are working.")
	if waiting := desk.readRecommendations(time.Now().Add(timeAfterFailure)); len(waiting) != 0 {
		t.Errorf("Deriba still waits after an hour: %v", waiting)
	}
}

// If the disk is full, Deriba cannot store the attempt. It must not send the question, because it would
// otherwise pay for a question every 5 minutes that the monthly limit does not include.
func TestDeribaAsksNothingThatItCannotNote(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{ProviderIsDown: true}, repair.PermissionOfAdministrator)
	fake := &fakeAssistant{choice: assistant.Choice{Answer: "Call your provider.", Action: assistant.ActionNone}}
	useAssistants(t, fake)
	desk := openTestDesk(t, t.TempDir())
	// A directory at this path prevents the creation of the file.
	err := os.MkdirAll(desk.recommendationsPath(), 0o700)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err = desk.recommend(t.Context()); err == nil {
			t.Error("the log does not say that Deriba could not store the question")
		}
	}
	if fake.questions != 0 {
		t.Errorf("Deriba asked %d questions", fake.questions)
	}
}

func TestATimeInTheFutureHasExpired(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	desk := openTestDesk(t, t.TempDir())
	// These times were stored while the clock was one year ahead.
	ahead := time.Now().AddDate(1, 0, 0)
	err := errors.Join(
		desk.writeRecommendations(map[string]card.Recommendation{"failed": {UnixSeconds: ahead.Unix()}, "answered": {Text: "Wait.", UnixSeconds: ahead.Unix()}}),
		desk.rememberExchange(ahead, "Zoom was bad at 3", assistant.Choice{Answer: "Your Wi-Fi was weak."}),
	)
	if err != nil {
		t.Fatal(err)
	}
	if waiting := desk.readRecommendations(time.Now()); len(waiting) != 0 {
		t.Errorf("Deriba waits until next year: %v", waiting)
	}
	if previous := desk.lastExchange(time.Now()); previous != nil {
		t.Errorf("the LLM still learns the last question: %+v", previous)
	}
}

func TestAnUnreachableLLMIsNoNews(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{ProviderIsDown: true}, repair.PermissionOfAdministrator)
	useAssistants(t, &fakeAssistant{err: errors.New("no route to host")})
	if err := openTestDesk(t, t.TempDir()).recommend(context.Background()); err != nil {
		t.Errorf("the log contains %v", err)
	}
}
