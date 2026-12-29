package main

// This file automatically requests advice from an LLM about a problem that Deriba cannot repair.

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"time"

	"deriba/internal/assistant"
	"deriba/internal/card"
	"deriba/internal/safefile"
)

const (
	// timeBetweenRecommendations is the time between two checks of the card.
	timeBetweenRecommendations = 5 * time.Minute
	// timeOfRecommendation is the time after which the advice about a problem expires. timeAfterFailure is the
	// delay after a request without a usable answer.
	timeOfRecommendation = 24 * time.Hour
	timeAfterFailure     = time.Hour
	// questionAboutProblem is the question about a card without a button.
	questionAboutProblem = "Why does this problem exist, and what is the one thing that I can do about it?"
)

func (desk *repairDesk) recommendationsPath() string {
	return filepath.Join(desk.invocation.paths.StateDirectory.Path, "recommendations.json")
}

// readRecommendations returns the answers that have not expired. It returns none if the file is missing or
// damaged.
func (desk *repairDesk) readRecommendations(now time.Time) map[string]card.Recommendation {
	var recommendations map[string]card.Recommendation
	content, err := os.ReadFile(desk.recommendationsPath())
	if err != nil || json.Unmarshal(content, &recommendations) != nil || recommendations == nil {
		return map[string]card.Recommendation{}
	}
	maps.DeleteFunc(recommendations, func(_ string, recommendation card.Recommendation) bool {
		longest := timeOfRecommendation
		if recommendation.Text == "" {
			longest = timeAfterFailure
		}
		// The time can be in the future if the clock was wrong when the answer was stored.
		age := now.Sub(time.Unix(recommendation.UnixSeconds, 0))
		return age < 0 || age >= longest
	})
	return recommendations
}

func (desk *repairDesk) recommendUntilEnd(ctx context.Context, report func(err error)) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(timeBetweenRecommendations):
		}
		err := desk.recommend(ctx)
		if err != nil && ctx.Err() == nil {
			report(err)
		}
	}
}

// recommend requests advice if the card shows a problem without a button. It requests advice about the same
// problem once a day, or after one hour if there was no usable answer.
func (desk *repairDesk) recommend(ctx context.Context) error {
	assistants, err := findAssistants(desk.invocation, true)
	if len(assistants) == 0 {
		return err
	}
	// The user may have changed the rules since the start of this process. Only a copy of the desk is changed,
	// because other tasks use the original at the same time.
	present := *desk
	err = present.readRulesAgain(ctx)
	if err != nil || present.needsLicense() {
		return err
	}
	input, err := present.look(ctx)
	if err != nil {
		return err
	}
	shown := card.New(input)
	_, wasAsked := input.Recommendations[shown.Headline]
	if shown.State != card.StateOpen || shown.Action != nil || wasAsked {
		return nil
	}
	request := present.requestOf(input, shown, questionAboutProblem)
	request.IsAutomatic = true
	// The attempt must be stored before the request. Otherwise, a failed write would cause a paid request every
	// 5 minutes.
	input.Recommendations[shown.Headline] = card.Recommendation{UnixSeconds: input.Now.Unix()}
	err = desk.writeRecommendations(input.Recommendations)
	if err != nil {
		return err
	}
	choice, consultErr := consult(ctx, desk.invocation, request)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	input.Recommendations[shown.Headline] = card.Recommendation{Text: choice.Answer, UnixSeconds: input.Now.Unix()}
	err = desk.writeRecommendations(input.Recommendations)
	if errors.Is(consultErr, assistant.ErrBroken) || errors.Is(consultErr, assistant.ErrKey) || errors.Is(consultErr, assistant.ErrLimit) || isAboutAccount(consultErr) {
		return errors.Join(err, consultErr)
	}
	// Other errors are not reported, because an LLM is often unreachable during a connection problem.
	return err
}

func (desk *repairDesk) writeRecommendations(recommendations map[string]card.Recommendation) error {
	content, err := json.Marshal(recommendations)
	if err != nil {
		return err
	}
	err = os.MkdirAll(filepath.Dir(desk.recommendationsPath()), 0o700)
	if err != nil {
		return err
	}
	return safefile.Sync((*os.File).Sync).CreateFile(desk.recommendationsPath(), content)
}
