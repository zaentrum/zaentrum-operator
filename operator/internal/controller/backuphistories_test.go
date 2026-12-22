package controller

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	zaentrumv1alpha1 "github.com/zaentrum/zaentrum-operator/operator/api/v1alpha1"
)

// Histories of many nights: planPruningHold says what a run is told, and the
// chart's script (files/postgres-backup.sh) which dumps go, its own function
// judge on real directories. What a history looks at is whether a dump of
// databases known to be good is left.

const oneDay = 24 * time.Hour

// madeDump is a dump on the history's claim.
type madeDump struct {
	at   time.Time
	good bool // of databases that no failed restore has touched
}

type history struct {
	t       *testing.T
	claim   string
	in      io.Writer
	out     *bufio.Reader
	r       *ZaentrumReconciler
	z       *zaentrumv1alpha1.Zaentrum
	now     time.Time
	ahead   time.Duration // the operator's clock, before the one that names the dumps
	version int
	good    bool // the databases, as they are
	dumps   map[string]madeDump

	most int      // the most dumps at once, the one being written with them
	lost string   // the night the last good dump went, or ""
	log  []string // what happened, for a failure's message
}

func newHistory(t *testing.T) *history {
	t.Helper()
	body, err := os.ReadFile("../../platform/chart/files/postgres-backup.sh")
	require.NoError(t, err)
	from, to := strings.Index(string(body), "# field prints the value"), strings.Index(string(body), "# js quotes a value")
	require.True(t, from > 0 && to > from)
	// The functions as they are, but for the clock and the record, which is read
	// here without a process for each dump: one shell judges every night.
	driver := "set -Eeuo pipefail\nname=''\n" + string(body[from:to]) + `
platform_of() { local l=""; read -r l <"$1" || true; printf '%s' "$l"; }
field() { case $1 in uid) printf '%s' "${2%% *}" ;; version) printf '%s' "${2#* }" ;; esac; }
date() { printf '%s\n' "$TEST_NOW"; }
RETENTION=7 PLATFORM_UID=this
while IFS='|' read -r dir name TEST_NOW KEEP_BEFORE KEEP_LAST_BEFORE RESTORED_AT; do
	kept=() whys=() gone=() holds=0
	judge
	for d in ${gone[@]+"${gone[@]}"}; do printf 'gone %s\n' "$d"; done
	for i in "${!kept[@]}"; do printf 'kept %s %s\n' "${kept[$i]}" "${whys[$i]}"; done
	echo end
done
`
	at := filepath.Join(t.TempDir(), "judge.sh")
	require.NoError(t, os.WriteFile(at, []byte(driver), 0o600))
	cmd := exec.Command("bash", at)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = in.Close(); _ = cmd.Wait() })
	h := &history{t: t, claim: t.TempDir(), in: in, out: bufio.NewReader(out), now: time.Date(2026, 1, 1, 0, 0, 5, 0, time.UTC),
		version: 1, good: true, dumps: map[string]madeDump{}, z: &zaentrumv1alpha1.Zaentrum{}}
	h.z.Annotations = map[string]string{}
	h.z.Status.Backup = &zaentrumv1alpha1.BackupStatus{}
	h.r = &ZaentrumReconciler{Now: func() time.Time { return h.now.Add(h.ahead) }}
	return h
}

func (h *history) say(f string, a ...any) {
	h.log = append(h.log, h.now.Format("01-02 15:04 ")+fmt.Sprintf(f, a...))
}

// names are the dumps on the claim, newest first; the good ones alone, or all.
func (h *history) names(goodOnly bool) []string {
	var out []string
	for n, d := range h.dumps {
		if d.good || !goodOnly {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	slices.Reverse(out)
	return out
}

func (h *history) backup() {
	h.t.Helper()
	hold := h.r.planPruningHold(context.Background(), h.z)
	name := h.now.Format(dumpNameLayout)
	require.NoError(h.t, os.Mkdir(filepath.Join(h.claim, name), 0o700))
	require.NoError(h.t, os.WriteFile(filepath.Join(h.claim, name, "backup.json"), fmt.Appendf(nil, "this v1.%d.0\n", h.version), 0o600))
	hadGood := len(h.names(true)) > 0
	h.dumps[name] = madeDump{h.now, h.good}
	h.most = max(h.most, len(h.dumps))
	_, err := fmt.Fprintf(h.in, "%s|%s|%d|%s|%s|%s\n", h.claim, name, h.now.Unix(), hold.KeepBefore, hold.KeepLastBefore, hold.RestoredAt)
	require.NoError(h.t, err)
	b := h.z.Status.Backup
	b.LastDump, b.Held = name, nil
	for {
		line, err := h.out.ReadString('\n')
		require.NoError(h.t, err)
		f := strings.Fields(line)
		if f[0] == "end" {
			break
		}
		if f[0] == "gone" {
			require.NoError(h.t, os.RemoveAll(filepath.Join(h.claim, f[1])))
			delete(h.dumps, f[1])
		} else if len(f) == 3 {
			b.Held = append(b.Held, zaentrumv1alpha1.HeldDump{Name: f[1], Reason: f[2]})
		}
	}
	if hadGood && h.lost == "" && len(h.names(true)) == 0 {
		h.lost = h.now.Format(time.DateOnly)
		h.say("the last good dump goes, told %+v", hold)
	}
}

// nights lets that many nights go by, with an update, and the backup before it,
// after every so many.
func (h *history) nights(count, updateEvery int) {
	h.t.Helper()
	for i := 1; i <= count; i++ {
		h.backup()
		if updateEvery > 0 && i%updateEvery == 0 {
			h.now = h.now.Add(6 * time.Hour)
			h.backup()
			h.version++
			h.now = h.now.Add(-6 * time.Hour)
		}
		h.now = h.now.Add(oneDay)
	}
}

// ended is a restore of ten minutes that ended just before the next night.
func (h *history) ended(dump string, result zaentrumv1alpha1.RestoreResult) {
	started := metav1.NewTime(h.r.now().Add(-6 * time.Hour).Truncate(time.Second))
	finished := metav1.NewTime(started.Add(10 * time.Minute))
	h.z.Status.Backup.Restore = &zaentrumv1alpha1.RestoreStatus{Request: dump + "#again", Result: result, StartedAt: &started, FinishedAt: &finished}
	h.r.planPruningHold(context.Background(), h.z)
	h.say("a restore of %s: %s", dump, result)
}

func (h *history) fail() {
	h.ended(h.names(false)[0], zaentrumv1alpha1.RestoreFailed)
	h.good = false
}

func (h *history) succeed(dump string) {
	h.good = h.dumps[dump].good
	h.ended(dump, zaentrumv1alpha1.RestoreSucceeded)
}

// resume sets the annotation to what the status says.
func (h *history) resume() {
	if held := h.z.Status.Backup.PruningHeld; held != nil {
		h.z.Annotations[zaentrumv1alpha1.BackupPruningResumeAnnotation] = stamp(held.Since.Time)
		h.r.planPruningHold(context.Background(), h.z)
		h.say("the annotation")
	}
}

// In no history does the last good dump go: failures, restores that succeed from
// any dump, good or not, requests refused, updates and the annotation, each at
// random. The one a rule by time cannot see is left out: a restore of a dump of
// an earlier bad spell, made before the first failure of this one.
func TestNoHistoryLosesTheLastGoodDump(t *testing.T) {
	for seed := int64(1); seed <= 8; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rnd := rand.New(rand.NewSource(seed))
			h := newHistory(t)
			var first, restored time.Time // this spell's first failure, and the success that ends it
			fromBad := 0
			for range 150 {
				update := 0
				if rnd.Intn(12) == 0 {
					update = 1
				}
				h.nights(1, update)
				switch rnd.Intn(20) {
				case 0:
					if first.IsZero() || (!restored.IsZero() && h.now.Add(-oneDay).After(restored)) {
						first = h.now.Add(-6 * time.Hour)
					}
					restored = time.Time{}
					h.fail()
				case 1, 2:
					names := h.names(false)
					dump := names[rnd.Intn(len(names))]
					if d := h.dumps[dump]; d.good {
						if restored.IsZero() {
							restored = h.now.Add(-6 * time.Hour)
						}
					} else if d.at.Before(first) {
						continue
					} else {
						restored = time.Time{}
						fromBad++
					}
					h.succeed(dump)
				case 3:
					h.resume()
				case 4:
					h.ended("yesterday", zaentrumv1alpha1.RestoreRefused)
				}
			}
			t.Logf("%d restores of a dump not good, %d good dumps left of %d, %d at most, the last good one lost %q",
				fromBad, len(h.names(true)), len(h.dumps), h.most, h.lost)
			assert.Empty(t, h.lost, strings.Join(h.log, "\n"))
		})
	}
}

// The histories that lost it, or never ended, each by one rule.
func TestHistoriesOfAFailedRestore(t *testing.T) {
	t.Parallel()
	for name, live := range map[string]func(h *history){
		"a dump made after the failure is restored": func(h *history) {
			h.nights(20, 0)
			h.fail()
			h.nights(10, 0)
			h.succeed(h.names(false)[0])
			h.nights(40, 0)
		},
		"and another restore fails, and the annotation": func(h *history) {
			h.nights(20, 0)
			h.fail()
			h.nights(10, 0)
			h.succeed(h.names(false)[0])
			h.nights(2, 0)
			h.fail()
			h.resume()
			h.nights(12, 0)
		},
		"a good dump is restored, then one made after the failure": func(h *history) {
			h.nights(20, 0)
			h.fail()
			h.nights(10, 0)
			bad := h.names(false)[0]
			h.succeed(h.names(true)[0])
			h.nights(2, 0)
			h.succeed(bad)
			h.nights(60, 0)
		},
		"the clock is set back between two failures": func(h *history) {
			h.nights(20, 0)
			h.fail()
			h.nights(1, 0)
			h.ahead = -10 * oneDay
			h.fail()
			h.ahead = 0
			h.nights(20, 0)
			assert.Len(h.t, h.names(true), 7, "all of them are held")
		},
		"the operator's clock is ahead, and a backup runs at once": func(h *history) {
			h.nights(20, 0)
			h.now = h.now.Add(-6*time.Hour + 10*time.Minute) // when the restore ended
			h.ahead = 6*time.Hour - 10*time.Minute + time.Minute
			h.fail()
			h.now = h.now.Add(2 * time.Second)
			h.backup()
			h.resume()
			h.ahead = 0
			h.now = h.now.Add(6*time.Hour - 10*time.Minute)
			h.nights(12, 0)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHistory(t)
			live(h)
			assert.Empty(t, h.lost, strings.Join(h.log, "\n"))
			assert.NotEmpty(t, h.names(true))
			assert.NotNil(t, h.z.Status.Backup.PruningHeld)
		})
	}
}

// The annotation after one failure says that the databases were good: the newest
// dump before the next failure stays, however many follow it.
func TestTheAnnotationIsBelievedAfterLaterFailures(t *testing.T) {
	t.Parallel()
	h := newHistory(t)
	h.nights(20, 0)
	h.fail()
	h.resume()
	h.good = true // the admin was right
	h.nights(40, 0)
	newest := h.names(true)[0]
	h.fail()
	h.nights(3, 0)
	h.fail()
	h.nights(3, 0)
	h.fail()
	h.resume()
	h.nights(20, 0)
	assert.Contains(t, h.dumps, newest, strings.Join(h.log, "\n"))
}

// A success earlier than the failure, by a clock set back, starts nothing; the
// next one does, and the hold ends.
func TestAHoldEndsAfterTheClockWasSetBack(t *testing.T) {
	t.Parallel()
	h := newHistory(t)
	h.nights(20, 0)
	h.fail()
	h.nights(2, 0)
	h.ahead = -5 * oneDay
	h.succeed(h.names(true)[0])
	h.ahead = 0
	h.nights(40, 0)
	require.NotNil(t, h.z.Status.Backup.PruningHeld)
	require.Nil(t, h.z.Status.Backup.PruningHeld.RestoredAt)
	good := h.names(true)
	h.succeed(good[len(good)-1])
	h.nights(32, 0)
	assert.Nil(t, h.z.Status.Backup.PruningHeld)
	assert.Len(t, h.dumps, 7)
	assert.Empty(t, h.lost)
}

// The size of the claim the README gives, from a full rotation with an update
// every ten days: 11 dumps, 21 after a failure, and more with each that follows
// before the hold of the one before has run out.
func TestHowManyDumpsTheClaimHolds(t *testing.T) {
	t.Parallel()
	h := newHistory(t)
	h.nights(60, 10)
	assert.LessOrEqual(t, h.most, 11)
	h.fail()
	h.nights(60, 10)
	t.Logf("after a failure: %d at most", h.most)
	assert.LessOrEqual(t, h.most, 21)
	assert.Greater(t, h.most, 18)

	h = newHistory(t)
	h.nights(60, 10)
	for range 4 {
		h.fail()
		h.nights(1, 0)
		h.succeed(h.names(true)[0])
		h.nights(20, 10)
	}
	t.Logf("four failures 21 days apart, a good restore after each: %d at most", h.most)
	assert.Greater(t, h.most, 21)
}
