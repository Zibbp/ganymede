package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverdatabasesql"
	"github.com/riverqueue/river/rivermigrate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zibbp/ganymede/ent"
	"github.com/zibbp/ganymede/internal/config"
	"github.com/zibbp/ganymede/internal/utils"
	"github.com/zibbp/ganymede/tests/pgtest"
)

func fakeWorkload(w Workload) workloadFunc {
	return func(context.Context) (Workload, error) { return w, nil }
}

func TestReservedBytes(t *testing.T) {
	t.Parallel()

	assert.Equal(t, int64(0), Workload{}.ReservedBytes())
	assert.Equal(t, int64(40+44), Workload{
		Captures: []Capture{
			{SizeBytes: 40, ConversionBytes: 44},
			{SizeBytes: 30, ConversionBytes: 33},
			{SizeBytes: 90}, // Kept as HLS.
		},
		Conversions: []Conversion{{RemainingBytes: 33}, {RemainingBytes: 7, Running: true}},
	}.ReservedBytes(), "every conversion plus the largest conversion of a running capture")
}

func TestCheckAddsReserveToCriticalThreshold(t *testing.T) {
	initTestConfig(t)

	workload := Workload{
		Captures: []Capture{{SizeBytes: 40 * gb, ConversionBytes: 44 * gb}},
	}
	cases := []struct {
		name    string
		free    int64
		want    State
		blocked bool
	}{
		{"reserve does not raise the warning threshold", 80 * gb, StateOK, false},
		{"at warning is warning", 50 * gb, StateWarning, true},
		{"at critical plus reserve is critical", 49 * gb, StateCritical, true},
	}
	setThresholds(t, true, 50, 5)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := newService("/tmp", 0, fakeProbe(tc.free, 100*gb))
			svc.workload = fakeWorkload(workload)
			status, err := svc.Check(context.Background())
			require.NoError(t, err)
			assert.Equal(t, tc.want, status.State)
			assert.Equal(t, tc.free, status.FreeBytes)
			if tc.blocked {
				assert.ErrorIs(t, Gate(context.Background(), svc), ErrLowSpace)
			} else {
				assert.NoError(t, Gate(context.Background(), svc))
			}
		})
	}
}

func TestCheckWorkloadFollowsSetting(t *testing.T) {
	initTestConfig(t)

	calls := 0
	svc := newService("/tmp", time.Minute, fakeProbe(60*gb, 100*gb))
	svc.workload = func(context.Context) (Workload, error) {
		calls++
		return Workload{Conversions: []Conversion{{RemainingBytes: 55 * gb}}}, nil
	}

	setThresholds(t, false, 50, 5)
	status, err := svc.Check(context.Background())
	require.NoError(t, err)
	assert.Equal(t, StateDisabled, status.State)
	assert.Equal(t, 0, calls, "nothing is measured while the check is disabled")

	// Enabling the check does not wait for the cached reading to expire.
	setThresholds(t, true, 50, 5)
	for range 3 {
		status, err = svc.Check(context.Background())
		require.NoError(t, err)
		assert.Equal(t, StateCritical, status.State)
	}
	assert.Equal(t, 1, calls, "the workload is cached with the reading")

	status, err = svc.Refresh(context.Background())
	require.NoError(t, err)
	assert.Equal(t, StateCritical, status.State)
	assert.Equal(t, 2, calls, "a refresh takes a new reading")
}

func TestCheckWorkloadErrorFailsOpen(t *testing.T) {
	initTestConfig(t)
	setThresholds(t, true, 50, 5)

	workloadErr := errors.New("query failed")
	svc := newService("/tmp", 0, fakeProbe(1*gb, 100*gb))
	svc.workload = func(context.Context) (Workload, error) { return Workload{}, workloadErr }
	status, err := svc.Refresh(context.Background())
	require.NoError(t, err)
	assert.Equal(t, StateUnknown, status.State)
	require.ErrorIs(t, status.Err, workloadErr)
	assert.NoError(t, Gate(context.Background(), svc))
}

func TestRefreshIgnoresOlderProbe(t *testing.T) {
	initTestConfig(t)
	setThresholds(t, true, 50, 5)

	started, release := make(chan struct{}), make(chan struct{})
	svc := newService("/tmp", 0, func(string) (int64, int64, error) {
		close(started)
		<-release
		return 1 * gb, 100 * gb, nil
	})
	checked := make(chan struct{})
	go func() {
		defer close(checked)
		_, _ = svc.Check(context.Background())
	}()
	<-started
	svc.mu.Lock()
	svc.probe = fakeProbe(60*gb, 100*gb)
	svc.mu.Unlock()

	refreshed := make(chan Status, 1)
	go func() {
		status, _ := svc.Refresh(context.Background())
		refreshed <- status
	}()
	close(release)
	assert.Equal(t, 60*gb, (<-refreshed).FreeBytes)
	<-checked
}

func TestCaptureToStop(t *testing.T) {
	t.Parallel()

	a := Capture{JobID: 1, SizeBytes: 40, ConversionBytes: 44}
	b := Capture{JobID: 2, SizeBytes: 30, ConversionBytes: 33}
	c := Capture{JobID: 3, SizeBytes: 20, ConversionBytes: 22}
	hls := Capture{JobID: 4, SizeBytes: 25}
	mp4 := []Capture{b, a, c}

	cases := []struct {
		name        string
		free        int64
		captures    []Capture
		conversions []Conversion
		want        int64
	}{
		{"largest fits", 44, mp4, nil, a.JobID},
		{"largest does not fit", 43, mp4, nil, b.JobID},
		{"none fits", 21, mp4, nil, c.JobID},
		{"running conversion keeps its space", 60, mp4, []Conversion{{RemainingBytes: 20, Running: true}}, b.JobID},
		{"waiting conversion holds no space", 44, mp4, []Conversion{{RemainingBytes: 60}}, a.JobID},
		{"hls needs no conversion", 0, append([]Capture{hls}, mp4...), nil, hls.JobID},
		{"hls fits next to an overestimated conversion", 0, append([]Capture{hls}, mp4...), []Conversion{{RemainingBytes: 5, Running: true}}, hls.JobID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The threshold is too high for a conversion to hold back a stop.
			status := Status{State: StateCritical, FreeBytes: tc.free, CriticalBytes: 200, Workload: Workload{Captures: tc.captures, Conversions: tc.conversions}}
			got, ok := status.CaptureToStop()
			require.True(t, ok)
			assert.Equal(t, tc.want, got.JobID)
		})
	}

	_, ok := Status{State: StateCritical}.CaptureToStop()
	assert.False(t, ok, "nothing is running")
}

// TestCaptureToStopHoldsBack follows a capture that is stopped, converted and
// moved over several watchdog passes.
func TestCaptureToStopHoldsBack(t *testing.T) {
	initTestConfig(t)

	const a, b = int64(1), int64(2)
	capture := func(jobID, size int64) Capture {
		return Capture{JobID: jobID, SizeBytes: size * gb, ConversionBytes: estimatedOutput(size * gb)}
	}
	conversion := func(remaining int64, running bool) Conversion {
		return Conversion{RemainingBytes: remaining * gb, Running: running}
	}
	type pass struct {
		name        string
		free        int64
		captures    []Capture
		conversions []Conversion
		want        int64 // Job to stop, 0 for none.
	}
	cases := []struct {
		name     string
		critical int
		passes   []pass
	}{
		{"conversion frees space", 5, []pass{
			{"stop the largest", 48, []Capture{capture(a, 40), capture(b, 10)}, nil, a},
			{"stopped capture is finishing", 48, []Capture{capture(b, 10)}, []Conversion{conversion(44, false)}, 0},
			{"converting", 28, []Capture{capture(b, 10)}, []Conversion{conversion(24, true)}, 0},
			{"another conversion waits", 28, []Capture{capture(b, 10)}, []Conversion{conversion(24, true), conversion(50, false)}, 0},
			{"output is complete", 8, []Capture{capture(b, 10)}, []Conversion{conversion(0, true)}, 0},
		}},
		{"buffer is used up", 5, []pass{
			{"stop the largest", 48, []Capture{capture(a, 40), capture(b, 10)}, nil, a},
			{"buffer above half", 27, []Capture{capture(b, 11)}, []Conversion{conversion(24, true)}, 0},
			{"buffer below half", 26, []Capture{capture(b, 12)}, []Conversion{conversion(24, true)}, b},
		}},
		{"no conversion fits", 5, []pass{
			{"stop the smallest", 9, []Capture{capture(a, 40), capture(b, 10)}, nil, b},
			{"stop the next one", 9, []Capture{capture(a, 40)}, []Conversion{conversion(11, false)}, a},
		}},
		{"capture kept as hls", 5, []pass{
			{"stop the largest", 5, []Capture{{JobID: a, SizeBytes: 40 * gb}, {JobID: b, SizeBytes: 10 * gb}}, nil, a},
			{"stopped capture is finishing", 5, []Capture{{JobID: b, SizeBytes: 10 * gb}}, []Conversion{conversion(0, false)}, 0},
			{"moving", 3, []Capture{{JobID: b, SizeBytes: 12 * gb}}, []Conversion{conversion(0, true)}, 0},
			{"buffer below half", 2, []Capture{{JobID: b, SizeBytes: 13 * gb}}, []Conversion{conversion(0, true)}, b},
		}},
		{"critical threshold 0", 0, []pass{
			{"stop the largest", 44, []Capture{capture(a, 40), capture(b, 10)}, nil, a},
			{"conversion just fits", 44, []Capture{capture(b, 10)}, []Conversion{conversion(44, false)}, 0},
			{"no space left for the output", 23, []Capture{capture(b, 10)}, []Conversion{conversion(24, true)}, b},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setThresholds(t, true, 50, tc.critical)
			for _, p := range tc.passes {
				svc := newService("/tmp", 0, fakeProbe(p.free*gb, 100*gb))
				svc.workload = fakeWorkload(Workload{Captures: p.captures, Conversions: p.conversions})
				status, err := svc.Refresh(context.Background())
				require.NoError(t, err)
				assert.Equal(t, StateCritical, status.State, p.name)
				got, ok := status.CaptureToStop()
				assert.Equal(t, p.want != 0, ok, p.name)
				assert.Equal(t, p.want, got.JobID, p.name)
			}
		})
	}
}

func TestConversionFits(t *testing.T) {
	t.Parallel()

	own := uuid.New()
	workload := Workload{Conversions: []Conversion{
		{QueueID: own, RemainingBytes: 50},
		{QueueID: uuid.New(), RemainingBytes: 20, Running: true},
		{QueueID: uuid.New(), RemainingBytes: 30},
	}}
	cases := []struct {
		name  string
		state State
		free  int64
		queue uuid.UUID
		want  bool
	}{
		{"fits next to the running conversion", StateCritical, 70, own, true},
		{"does not fit next to the running conversion", StateCritical, 69, own, false},
		{"nothing to convert", StateCritical, 0, uuid.New(), true},
		{"check disabled", StateDisabled, 0, own, true},
		{"free space unknown", StateUnknown, 0, own, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, fits := Status{State: tc.state, FreeBytes: tc.free, Workload: workload}.ConversionFits(tc.queue)
			assert.Equal(t, tc.want, fits)
		})
	}
}

// TestWaitingConversionIsCritical covers the system warning: the watchdog sends
// it for the critical state.
func TestWaitingConversionIsCritical(t *testing.T) {
	initTestConfig(t)
	setThresholds(t, true, 1, 0)

	own := uuid.New()
	svc := newService("/tmp", 0, fakeProbe(69*gb, 100*gb))
	svc.workload = fakeWorkload(Workload{Conversions: []Conversion{
		{QueueID: own, RemainingBytes: 50 * gb},
		{QueueID: uuid.New(), RemainingBytes: 20 * gb, Running: true},
	}})
	status, err := svc.Refresh(context.Background())
	require.NoError(t, err)
	_, fits := status.ConversionFits(own)
	assert.False(t, fits)
	assert.Equal(t, StateCritical, status.State)
}

type captureJobArgs struct {
	Input struct {
		QueueID uuid.UUID `json:"queue_id"`
	} `json:"input"`
}

func (captureJobArgs) Kind() string { return string(utils.TaskDownloadLiveVideo) }

func TestCollectWorkload(t *testing.T) {
	initTestConfig(t)
	tempDir := t.TempDir()
	ctx := t.Context()
	db := pgtest.Open(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	require.NoError(t, client.Schema.Create(ctx))
	migrator, err := rivermigrate.New(riverdatabasesql.New(db), nil)
	require.NoError(t, err)
	_, err = migrator.Migrate(ctx, rivermigrate.DirectionUp, nil)
	require.NoError(t, err)
	jobs, err := river.NewClient(riverdatabasesql.New(db), &river.Config{})
	require.NoError(t, err)
	channel := client.Channel.Create().SetName("test").SetDisplayName("Test").SetImagePath("").SaveX(ctx)

	write := func(path string, size int, age time.Duration) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, make([]byte, size), 0o644))
		modified := time.Now().Add(-age)
		require.NoError(t, os.Chtimes(path, modified, modified))
	}

	type archive struct {
		status   utils.ArchiveStatus
		live     bool
		finalHLS bool
		job      string // "running" or "stopping" capture job
		convert  utils.TaskStatus
		download int // single file of a VOD download
		segments int // HLS directory
		partial  int // MP4 export that is being written
		stale    int // MP4 export left behind by a crash
		mp4      int // finished MP4 export
		move     utils.TaskStatus
	}
	create := func(name string, a archive) uuid.UUID {
		t.Helper()
		hlsDir := filepath.Join(tempDir, name+"-video_hls0")
		download := filepath.Join(tempDir, name+"-video.mp4")
		convert := filepath.Join(tempDir, name+"-video-convert.mp4")
		if a.live {
			// The playlist must not be mistaken for the capture.
			download = filepath.Join(hlsDir, name+"-video.m3u8")
		}
		for path, size := range map[string]int{
			download: a.download, filepath.Join(hlsDir, name+"_segment000000.m4s"): a.segments / 2,
			filepath.Join(hlsDir, name+"_segment000001.m4s"): a.segments - a.segments/2,
			convert + ".tmp-2": a.partial, convert: a.mp4,
		} {
			if size > 0 {
				write(path, size, 0)
			}
		}
		if a.stale > 0 {
			write(convert+".tmp-1", a.stale, time.Hour)
		}
		vod := client.Vod.Create().SetChannel(channel).SetExtID(name).SetTitle(name).
			SetWebThumbnailPath("").SetVideoPath("").SetStatus(a.status).
			SetTmpVideoDownloadPath(download).SetTmpVideoConvertPath(convert).SetTmpVideoHlsPath(hlsDir)
		if a.finalHLS {
			vod.SetVideoHlsPath("/videos/" + name)
		}
		if a.move == "" {
			a.move = utils.Pending
		}
		queue := client.Queue.Create().SetVod(vod.SaveX(ctx)).SetLiveArchive(a.live).SetTaskVideoConvert(a.convert).SetTaskVideoMove(a.move).SaveX(ctx)
		if a.job != "" {
			var args captureJobArgs
			args.Input.QueueID = queue.ID
			result, err := jobs.Insert(ctx, args, nil)
			require.NoError(t, err)
			_, err = db.ExecContext(ctx, `UPDATE river_job SET state = 'running' WHERE id = $1`, result.Job.ID)
			require.NoError(t, err)
			if a.job == "stopping" {
				_, err = jobs.JobCancel(ctx, result.Job.ID)
				require.NoError(t, err)
			}
		}
		return queue.ID
	}

	running := create("running", archive{status: utils.ArchiveRunning, live: true, job: "running", convert: utils.Pending, segments: 1000})
	runningHLS := create("running-hls", archive{status: utils.ArchiveRunning, live: true, finalHLS: true, job: "running", convert: utils.Pending, segments: 3000})
	stopping := create("stopping", archive{status: utils.ArchiveRunning, live: true, job: "stopping", convert: utils.Pending, segments: 200})
	orphaned := create("orphaned", archive{status: utils.ArchiveRunning, live: true, convert: utils.Pending, segments: 300})
	waiting := create("waiting", archive{status: utils.ArchiveFinalizing, live: true, convert: utils.Pending, segments: 100, stale: 90})
	converting := create("converting", archive{status: utils.ArchiveFinalizing, live: true, convert: utils.Running, segments: 100, stale: 90, partial: 30})
	vodWaiting := create("vod-waiting", archive{status: utils.ArchiveFinalizing, convert: utils.Pending, download: 100, mp4: 100})
	vodMP4 := create("vod-mp4", archive{status: utils.ArchiveFinalizing, convert: utils.Running, download: 100, partial: 30})
	vodHLS := create("vod-hls", archive{status: utils.ArchiveFinalizing, convert: utils.Running, download: 100, mp4: 100, segments: 40})
	stoppingHLS := create("stopping-hls", archive{status: utils.ArchiveRunning, live: true, finalHLS: true, job: "stopping", convert: utils.Pending, segments: 100})
	finalizingHLS := create("finalizing-hls", archive{status: utils.ArchiveFinalizing, live: true, finalHLS: true, convert: utils.Pending, segments: 100})
	exported := create("exported", archive{status: utils.ArchiveFinalizing, live: true, convert: utils.Pending, segments: 100, mp4: 100})
	moving := create("moving", archive{status: utils.ArchiveFinalizing, live: true, convert: utils.Success, segments: 100, mp4: 100, move: utils.Running})
	movingHLS := create("moving-hls", archive{status: utils.ArchiveFinalizing, live: true, finalHLS: true, convert: utils.Success, segments: 100, move: utils.Running})
	create("moved", archive{status: utils.ArchiveFinalizing, live: true, convert: utils.Success, move: utils.Success})
	create("downloading", archive{status: utils.ArchiveRunning, convert: utils.Pending, download: 100})
	create("failed", archive{status: utils.ArchiveFailed, live: true, convert: utils.Failed, segments: 100})

	collect := func(saveAsHls bool) (map[uuid.UUID]Capture, map[uuid.UUID]Conversion) {
		t.Helper()
		config.Get().Archive.SaveAsHls = saveAsHls
		workload, err := collectWorkload(ctx, client, jobs)
		require.NoError(t, err)
		captures, conversions := map[uuid.UUID]Capture{}, map[uuid.UUID]Conversion{}
		for _, c := range workload.Captures {
			captures[c.QueueID] = c
		}
		for _, c := range workload.Conversions {
			conversions[c.QueueID] = c
		}
		return captures, conversions
	}

	captures, conversions := collect(false)
	require.Len(t, captures, 2)
	assert.Equal(t, int64(1000), captures[running].SizeBytes)
	assert.Equal(t, int64(1100), captures[running].ConversionBytes)
	assert.NotZero(t, captures[running].JobID)
	assert.Equal(t, int64(3000), captures[runningHLS].SizeBytes)
	assert.Zero(t, captures[runningHLS].ConversionBytes)
	assert.Equal(t, map[uuid.UUID]Conversion{
		stopping:   {QueueID: stopping, RemainingBytes: 220},
		orphaned:   {QueueID: orphaned, RemainingBytes: 330},
		waiting:    {QueueID: waiting, RemainingBytes: 110},
		converting: {QueueID: converting, RemainingBytes: 80, Running: true},
		vodWaiting: {QueueID: vodWaiting, RemainingBytes: 110},
		vodMP4:     {QueueID: vodMP4, RemainingBytes: 80, Running: true},
		vodHLS:     {QueueID: vodHLS, Running: true},
		exported:   {QueueID: exported},
		moving:     {QueueID: moving, Running: true},
		// Kept as HLS: nothing to write, but the space is freed by the move.
		stoppingHLS:   {QueueID: stoppingHLS},
		finalizingHLS: {QueueID: finalizingHLS},
		movingHLS:     {QueueID: movingHLS, Running: true},
	}, conversions)

	// A VOD that is saved as HLS needs a second copy after the MP4.
	_, conversions = collect(true)
	assert.Equal(t, int64(220), conversions[vodWaiting].RemainingBytes)
	assert.Equal(t, int64(80+110), conversions[vodMP4].RemainingBytes)
	assert.Equal(t, int64(110-40), conversions[vodHLS].RemainingBytes)
	assert.Equal(t, int64(110), conversions[waiting].RemainingBytes, "live archives are not affected")
}
