// Package suggest finds the word that a user probably meant when they misspelled one. All "did you mean ...?"
// suggestions in Deriba use it.
package suggest

import (
	"fmt"
	"strings"
)

// A candidate is suggested only if its edit distance to the word is less than suggestionDistanceLimit.
const suggestionDistanceLimit = 3

// DidYouMean returns ` (did you mean "CANDIDATE"?)` for the candidate closest to word, ignoring case. It
// returns an empty string if no candidate is similar enough. The edit distance must be less than
// suggestionDistanceLimit and less than the length of word, so that a short word is not "corrected" to an
// unrelated one.
func DidYouMean(word string, candidates []string) string {
	lowerCaseWord := strings.ToLower(word)
	bestCandidate := ""
	bestDistance := suggestionDistanceLimit
	for _, candidate := range candidates {
		distance := editDistance(lowerCaseWord, strings.ToLower(candidate))
		if distance < bestDistance && distance < len(word) {
			bestCandidate = candidate
			bestDistance = distance
		}
	}
	if bestCandidate == "" {
		return ""
	}
	return fmt.Sprintf(" (did you mean %q?)", bestCandidate)
}

// editDistance returns the optimal string alignment distance between two strings. Unlike the Levenshtein
// distance, it counts a swap of two adjacent bytes as one edit, because swapped letters are a common typing
// mistake ("prot" for "port").
func editDistance(first, second string) int {
	distances := make([][]int, len(first)+1)
	for i := range distances {
		distances[i] = make([]int, len(second)+1)
		distances[i][0] = i
	}
	for j := 0; j <= len(second); j++ {
		distances[0][j] = j
	}
	for i := 1; i <= len(first); i++ {
		for j := 1; j <= len(second); j++ {
			substitutionCost := 1
			if first[i-1] == second[j-1] {
				substitutionCost = 0
			}
			deletion := distances[i-1][j] + 1
			insertion := distances[i][j-1] + 1
			substitution := distances[i-1][j-1] + substitutionCost
			distances[i][j] = min(deletion, insertion, substitution)
			isAdjacentSwap := i > 1 && j > 1 && first[i-1] == second[j-2] && first[i-2] == second[j-1]
			if isAdjacentSwap {
				distances[i][j] = min(distances[i][j], distances[i-2][j-2]+1)
			}
		}
	}
	return distances[len(first)][len(second)]
}
