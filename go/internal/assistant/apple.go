package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Apple sends requests to Apple's language model on this Mac, using the program in contrib/macos/model. The
// model is small, so it receives shorter instructions, no tools, and only the actions none and repair.
type Apple struct{ Program string }

// ErrUnavailable is returned if the Mac does not provide the model.
var ErrUnavailable = errors.New("the language model of Apple is not available on this Mac")

// statusWithoutModel is the exit status of the program if the model is not available. Other failures have a
// different status.
const statusWithoutModel = 1

const instructionsOfApple = `You answer the messages that a person writes to Deriba, a program that repairs the internet connection of their Mac. You get the state of the connection as JSON. "text" is the message, and "previous" contains the previous question and your answer.

Write at most two short sentences with simple words in the language of "text": the cause of the problem and the next step of the person. Name only a cause that the document shows. If the cause is unknown, say so.

Choose the action "repair" only if one of "possible_repairs" probably solves the problem, and write its name into "repair". Otherwise, choose "none" for both. Copy placeholders such as [VPN 1] unchanged.`

// mostProblemsOfApple keeps the prompt short, because the context of the model is small.
const mostProblemsOfApple = 4

func (apple Apple) Recommend(ctx context.Context, request Request) (Choice, error) {
	request.Case.Problems = request.Case.Problems[:min(len(request.Case.Problems), mostProblemsOfApple)]
	document, err := request.document()
	if err != nil {
		return Choice{}, err
	}
	actionsOfApple, repairs := []Action{ActionNone}, []string{string(noRepair)}
	for _, possible := range request.Case.PossibleRepairs {
		repairs = append(repairs, string(possible.Repair))
	}
	if len(repairs) > 1 {
		actionsOfApple = append(actionsOfApple, ActionRepair)
	}
	question := map[string]any{
		"instructions": instructionsOfApple, "prompt": document, "actions": actionsOfApple, "repairs": repairs,
	}
	choice, err := apple.ask(ctx, request, question)
	if errors.Is(err, ErrBroken) {
		question["prompt"] = document + "\n\n" + askAgain(err)
		return apple.ask(ctx, request, question)
	}
	return choice, err
}

func (apple Apple) ask(ctx context.Context, request Request, question map[string]any) (Choice, error) {
	input, err := json.Marshal(question)
	if err != nil {
		return Choice{}, err
	}
	command := exec.CommandContext(ctx, apple.Program)
	command.Stdin = bytes.NewReader(input)
	output, err := command.Output()
	var failure *exec.ExitError
	switch {
	case err == nil:
		return readChoice(string(output), request, SourceApple)
	case ctx.Err() != nil:
		return Choice{}, ctx.Err()
	case !errors.As(err, &failure):
		return Choice{}, err
	case failure.ExitCode() == statusWithoutModel:
		return Choice{}, fmt.Errorf("%w: %s", ErrUnavailable, strings.TrimSpace(string(failure.Stderr)))
	}
	return Choice{}, fmt.Errorf("%w: %s", ErrBroken, strings.TrimSpace(string(failure.Stderr)))
}
