package record

import (
	"testing"
	"time"

	"deriba/internal/sampler"
)

func TestShortWakesBelongToOnePause(t *testing.T) {
	story := newStory(t, "a")
	story.play("a ..........")
	story.sleep(20 * time.Minute)
	story.play("a nnnnnnnns")
	story.sleep(20 * time.Minute)
	story.play("a nnns")
	story.sleep(20 * time.Second)
	story.play("a nnnn")
	story.sleep(20 * time.Minute)
	// The minutes in which the computer was awake have records.
	story.requireRecords(
		"minute 08:00: a 10 sent 0 lost",
		"minute 08:20: a 0 sent 0 lost",
		"minute 08:40: a 0 sent 0 lost",
	)
	story.play("a nn.......")
	story.requireRecords("sleep from 08:00:10 until 09:00:47")
}

func TestAPauseHasItsRecordAlsoWithoutAnotherPing(t *testing.T) {
	story := newStory(t, "a")
	story.play("a .")
	story.sleep(10 * time.Minute)
	story.play("a " + seconds(119, "b"))
	story.requireRecords(
		"minute 08:00: a 1 sent 0 lost",
		"minute 08:10: a 0 sent 0 lost",
		"minute 08:11: a 0 sent 0 lost",
	)
	story.play("a b")
	story.requireRecords("sleep from 08:00:01 until 08:10:01")
}

func TestAClockThatIsSetBackByAnHourRepeatsItsMinutes(t *testing.T) {
	story := newStory(t, "a")
	story.play("a " + seconds(80, ".") + "xxx")
	story.setClockBack(time.Hour)
	story.play("a " + seconds(97, "."))
	story.requireRecords(
		"minute 08:00: a 60 sent 0 lost",
		"minute 08:01: a 20 sent 0 lost",
		"clock from 08:01:23 to 07:01:23",
		"minute 07:01: a 37 sent 0 lost",
		"minute 07:02: a 60 sent 0 lost",
	)
}

func TestAClockThatWasSetBackWhileTheRecorderDidNotRun(t *testing.T) {
	story := newStory(t, "a")
	story.play("a " + seconds(80, "."))
	story.sleep(time.Minute)
	story.startAgain(-time.Hour, "a")
	story.play("a .")
	story.requireRecords(
		"minute 08:00: a 60 sent 0 lost",
		"minute 08:01: a 20 sent 0 lost",
		"minute 08:02: a 0 sent 0 lost",
		"sleep from 08:01:20 until 08:02:20",
		"clock from 08:02:20 to 07:02:20",
	)
}

// Some computers start with a wrong clock and correct it after the network is connected.
func TestACorrectedClockAlsoCorrectsThePauseBeforeIt(t *testing.T) {
	story := newStory(t, "a")
	story.play("a .")
	story.pause(4*time.Hour, sampler.PausedByStop)
	story.play("a " + seconds(20, "x"))
	story.setClockBack(3 * time.Hour)
	story.play("a .")
	story.requireRecords(
		"minute 08:00: a 1 sent 0 lost",
		"minute 12:00: a 0 sent 0 lost",
		"stop from 08:00:01 until 09:00:01",
		"clock from 12:00:21 to 09:00:21",
	)
}

func TestTheTimeStandsStillAfterASmallCorrectionOfTheClock(t *testing.T) {
	story := newStory(t, "a")
	story.play("a " + seconds(70, "."))
	story.setClockBack(20 * time.Second)
	story.play("a " + seconds(70, "."))
	story.requireRecords(
		"minute 08:00: a 60 sent 0 lost",
		"minute 08:01: a 80 sent 0 lost",
	)
}

func TestASleepAfterASmallCorrectionOfTheClock(t *testing.T) {
	// The sleep ends before builder.now, which does not advance after a small backward correction of the clock.
	story := newStory(t, "a")
	story.play("a " + seconds(61, "."))
	story.setClockBack(3 * time.Second)
	story.sleep(time.Second)
	story.play("a " + seconds(61, "."))
	story.requireRecords(
		"minute 08:00: a 60 sent 0 lost",
		"sleep from 08:00:58 until 08:00:59",
		"minute 08:01: a 62 sent 0 lost",
	)
}

func TestAProgramThatWasStoppedMakesAPause(t *testing.T) {
	story := newStory(t, "a")
	story.play("a " + seconds(10, ".") + seconds(80, "x"))
	story.pause(10*time.Minute, sampler.PausedByStop)
	story.play("a .")
	story.requireRecords(
		"silence of a from 08:00:10 until now (): 60 no_answer",
		"minute 08:00: a 60 sent 50 lost",
		"silence of a from 08:00:10 until 08:01:30 (stop): 80 no_answer",
		"minute 08:01: a 30 sent 30 lost",
		"stop from 08:01:30 until 08:11:30",
	)
}

func TestARecorderThatDidNotRunMakesAPause(t *testing.T) {
	story := newStory(t, "a")
	story.play("a .......xxx")
	story.startAgain(10*time.Minute, "a")
	story.play("a xxx...")
	story.requireRecords(
		"minute 08:00: a 7 sent 0 lost",
		"stop from 08:00:10 until 08:10:10",
	)
}

// A wrong digit in the log can move the time by centuries. Creating all minutes of this time would take
// hours.
func TestAnImpossibleTimeIsAPause(t *testing.T) {
	story := newStory(t, "a")
	story.play("a ...")
	story.now = story.now.AddDate(200, 0, 0)
	story.play("a ...")
	story.requireRecords(
		"minute 08:00: a 3 sent 0 lost",
		"stop from 08:00:03 until 08:00:03",
	)
}
