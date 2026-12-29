package record

// smallestLossPercent is the smallest value above 0% in files and JSON documents, which contain three
// decimals.
const smallestLossPercent = 0.001

// DistinctLossPercent ensures that the rounded loss is above 0% if a ping was lost and below 100% if a ping
// was answered. Otherwise, one lost ping out of 500,000 would appear as 0%. Both counts include pings that
// could not be sent.
func DistinctLossPercent(lossPercent float64, pingCount int, lostCount int) float64 {
	if lostCount == 0 || lostCount == pingCount {
		return lossPercent
	}
	return min(max(lossPercent, smallestLossPercent), 100-smallestLossPercent)
}
