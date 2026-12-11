package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/zaiwuli/Loom/internal/p115"
	"github.com/zaiwuli/Loom/internal/storage"
	"github.com/zaiwuli/Loom/internal/worker"
)

func TestCloudExtractQueueSerialFIFOAndDedup(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ctx := context.Background()

	var mu sync.Mutex
	var submittedOrder []string
	srv.cloudExtractSubmitter = func(_ context.Context, p cloudExtractParams) (cloudExtractSubmitResult, error) {
		mu.Lock()
		submittedOrder = append(submittedOrder, p.Pickcode)
		mu.Unlock()
		return cloudExtractSubmitResult{
			ExtractID: "ext-" + p.Pickcode,
			SourceURI: buildCloudExtractSourceMeta(p.Pickcode, p.FID, p.SourceCID, "2026-12-10", p.Trigger),
			TargetCID: "9001",
			DateLabel: "2026-12-10",
			DetailMsg: "115 云端解压进行中",
		}, nil
	}

	// Enqueue 3 archives.
	var taskIDs []int64
	for i, pc := range []string{"pc-1", "pc-2", "pc-3"} {
		res, err := srv.enqueueCloudExtract(ctx, cloudExtractParams{
			Pickcode:  pc,
			FID:       fmt.Sprintf("fid-%d", i+1),
			SourceCID: "src-100",
			FileName:  fmt.Sprintf("archive-%d.zip", i+1),
			Trigger:   "bark",
		})
		if err != nil {
			t.Fatalf("enqueue %s failed: %v", pc, err)
		}
		if res.Deduped {
			t.Fatalf("expected %s not deduped", pc)
		}
		taskIDs = append(taskIDs, res.TaskID)
	}

	// Duplicate enqueue while queued should be deduplicated.
	dupRes, err := srv.enqueueCloudExtract(ctx, cloudExtractParams{
		Pickcode: "pc-2",
		FileName: "archive-2.zip",
		Trigger:  "bark",
	})
	if err != nil {
		t.Fatalf("dup enqueue failed: %v", err)
	}
	if !dupRes.Deduped || dupRes.TaskID != taskIDs[1] {
		t.Fatalf("expected deduped task_id=%d, got %+v", taskIDs[1], dupRes)
	}

	// First pass: only pc-1 should start; pc-2 and pc-3 stay queued.
	srv.processCloudExtractQueueOnce(ctx)
	if len(submittedOrder) != 1 || submittedOrder[0] != "pc-1" {
		t.Fatalf("expected only pc-1 submitted, got %v", submittedOrder)
	}
	t1, _ := srv.store.GetTask(ctx, taskIDs[0])
	t2, _ := srv.store.GetTask(ctx, taskIDs[1])
	t3, _ := srv.store.GetTask(ctx, taskIDs[2])
	if t1.Status != "running" || t1.Stage != "extract_poll" || t1.Identity != "ext-pc-1" {
		t.Fatalf("unexpected task1 state: %+v", t1)
	}
	if t2.Status != "queued" || t2.Stage != "cloud_extract_queue" {
		t.Fatalf("unexpected task2 state: %+v", t2)
	}
	if t3.Status != "queued" || t3.Stage != "cloud_extract_queue" {
		t.Fatalf("unexpected task3 state: %+v", t3)
	}

	// Calling processor again while pc-1 is still running must NOT start pc-2.
	srv.processCloudExtractQueueOnce(ctx)
	if len(submittedOrder) != 1 {
		t.Fatalf("expected still 1 submitted while running, got %v", submittedOrder)
	}

	// Duplicate enqueue while running should also be deduplicated.
	dupRun, err := srv.enqueueCloudExtract(ctx, cloudExtractParams{Pickcode: "pc-1", Trigger: "bark"})
	if err != nil || !dupRun.Deduped || dupRun.TaskID != taskIDs[0] {
		t.Fatalf("expected running pc-1 deduped, got %+v err=%v", dupRun, err)
	}

	// Mark pc-1 done -> next pass starts pc-2.
	_, _ = srv.store.TransitionTaskStatus(ctx, taskIDs[0], []string{"running"}, "done", "done", "ok")
	srv.processCloudExtractQueueOnce(ctx)
	if len(submittedOrder) != 2 || submittedOrder[1] != "pc-2" {
		t.Fatalf("expected pc-2 submitted after pc-1 done, got %v", submittedOrder)
	}

	// Mark pc-2 done -> next pass starts pc-3.
	_, _ = srv.store.TransitionTaskStatus(ctx, taskIDs[1], []string{"running"}, "done", "done", "ok")
	srv.processCloudExtractQueueOnce(ctx)
	if len(submittedOrder) != 3 || submittedOrder[2] != "pc-3" {
		t.Fatalf("expected pc-3 submitted after pc-2 done, got %v", submittedOrder)
	}
}

func TestCloudExtractQueueRequeueOn51012AndSkipBadArchive(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ctx := context.Background()

	attempts := 0
	srv.cloudExtractSubmitter = func(_ context.Context, p cloudExtractParams) (cloudExtractSubmitResult, error) {
		if p.Pickcode == "pc-busy" {
			attempts++
			if attempts == 1 {
				return cloudExtractSubmitResult{}, &cloudExtractError{
					HTTPStatus: http.StatusBadGateway,
					Message:    "启动云端解压失败：REMOTE_REJECTED (已有文件正在解压中，请稍后再试, remote=51012)",
					Cause:      &p115.AdapterError{Code: "REMOTE_REJECTED", RemoteCode: "51012", Step: "已有文件正在解压中，请稍后再试"},
				}
			}
		}
		if p.Pickcode == "pc-bad" {
			return cloudExtractSubmitResult{}, &cloudExtractError{
				HTTPStatus:    http.StatusUnprocessableEntity,
				ExtractStatus: "password",
				Message:       "压缩包需要密码或密码错误",
			}
		}
		return cloudExtractSubmitResult{
			ExtractID: "ext-" + p.Pickcode,
			SourceURI: buildCloudExtractSourceMeta(p.Pickcode, p.FID, p.SourceCID, "", p.Trigger),
			TargetCID: "9001",
			DetailMsg: "ok",
		}, nil
	}

	rBusy, _ := srv.enqueueCloudExtract(ctx, cloudExtractParams{Pickcode: "pc-busy", FileName: "busy.zip", Trigger: "bark"})
	rBad, _ := srv.enqueueCloudExtract(ctx, cloudExtractParams{Pickcode: "pc-bad", FileName: "bad.zip", Trigger: "bark"})
	rGood, _ := srv.enqueueCloudExtract(ctx, cloudExtractParams{Pickcode: "pc-good", FileName: "good.zip", Trigger: "bark"})

	// First pass hits 51012 -> pc-busy must return to queued and enter backoff.
	srv.processCloudExtractQueueOnce(ctx)
	tBusy, _ := srv.store.GetTask(ctx, rBusy.TaskID)
	if tBusy.Status != "queued" || tBusy.Stage != "cloud_extract_queue" {
		t.Fatalf("expected pc-busy requeued on 51012, got %+v", tBusy)
	}
	if !srv.isCloudExtractBackedOff() {
		t.Fatalf("expected backoff enabled after 51012")
	}

	// Clear backoff -> retry succeeds for pc-busy.
	srv.clearCloudExtractBackoff()
	srv.processCloudExtractQueueOnce(ctx)
	tBusy, _ = srv.store.GetTask(ctx, rBusy.TaskID)
	if tBusy.Status != "running" || tBusy.Stage != "extract_poll" {
		t.Fatalf("expected pc-busy running after retry, got %+v", tBusy)
	}

	// Complete pc-busy -> next pass fails pc-bad and immediately starts pc-good.
	_, _ = srv.store.TransitionTaskStatus(ctx, rBusy.TaskID, []string{"running"}, "done", "done", "ok")
	srv.processCloudExtractQueueOnce(ctx)
	tBad, _ := srv.store.GetTask(ctx, rBad.TaskID)
	tGood, _ := srv.store.GetTask(ctx, rGood.TaskID)
	if tBad.Status != "failed" {
		t.Fatalf("expected pc-bad failed, got %+v", tBad)
	}
	if tGood.Status != "running" || tGood.Stage != "extract_poll" {
		t.Fatalf("expected pc-good started after bad archive skipped, got %+v", tGood)
	}
}

func TestCloudExtractQueueRequeueOrphanedAfterRestart(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ctx := context.Background()

	created, err := srv.store.CreateTask(ctx, storage.Task{
		Kind:      "extract",
		SourceURI: "pc-restart|fid-9|cid-8||bark",
		Title:     "云端解压：restart.zip",
		Status:    "running",
		Stage:     "cloud_extract_queue",
		Detail:    "正在向 115 提交云端解压...",
	})
	if err != nil {
		t.Fatalf("seed orphaned task failed: %v", err)
	}

	n, err := srv.store.RequeueOrphanedCloudExtractSubmissions(ctx)
	if err != nil || n != 1 {
		t.Fatalf("expected 1 orphaned task requeued, got n=%d err=%v", n, err)
	}

	var gotParams cloudExtractParams
	srv.cloudExtractSubmitter = func(_ context.Context, p cloudExtractParams) (cloudExtractSubmitResult, error) {
		gotParams = p
		return cloudExtractSubmitResult{
			ExtractID: "ext-restart",
			SourceURI: buildCloudExtractSourceMeta(p.Pickcode, p.FID, p.SourceCID, "", p.Trigger),
			TargetCID: "cid-8",
			DetailMsg: "ok",
		}, nil
	}

	srv.processCloudExtractQueueOnce(ctx)
	if gotParams.Pickcode != "pc-restart" || gotParams.FID != "fid-9" || gotParams.SourceCID != "cid-8" || !gotParams.FallbackToSource {
		t.Fatalf("unexpected reconstructed params after restart: %+v", gotParams)
	}
	tAfter, _ := srv.store.GetTask(ctx, created.ID)
	if tAfter.Status != "running" || tAfter.Stage != "extract_poll" || tAfter.Identity != "ext-restart" {
		t.Fatalf("unexpected task state after restart recovery: %+v", tAfter)
	}
}

func TestCloudExtractAutoFallbackToLocal7zzAndTaskRetry(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ctx := context.Background()

	var fallbackCalls []localExtract115Params
	var nextLocalID int64 = 500
	srv.localExtract115Enqueuer = func(_ context.Context, p localExtract115Params) (storage.Task, int, error) {
		fallbackCalls = append(fallbackCalls, p)
		nextLocalID++
		return storage.Task{ID: nextLocalID, Kind: "extract", Status: "queued", Stage: "local_extract"}, http.StatusAccepted, nil
	}

	srv.cloudExtractSubmitter = func(_ context.Context, p cloudExtractParams) (cloudExtractSubmitResult, error) {
		return cloudExtractSubmitResult{}, &cloudExtractError{
			HTTPStatus:    http.StatusUnprocessableEntity,
			ExtractStatus: "failed",
			Message:       "115 云端解压预处理失败（格式不支持或包已损坏）",
		}
	}

	// 1. Submit failure -> auto fallback to local 7zz.
	enq, err := srv.enqueueCloudExtract(ctx, cloudExtractParams{
		Pickcode:  "pc-unsupported",
		FID:       "fid-77",
		SourceCID: "cid-88",
		FileName:  "special.7z",
		Trigger:   "bark",
	})
	if err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}
	srv.processCloudExtractQueueOnce(ctx)

	if len(fallbackCalls) != 1 || fallbackCalls[0].Pickcode != "pc-unsupported" || fallbackCalls[0].FID != "fid-77" {
		t.Fatalf("expected 1 local fallback call for pc-unsupported, got %+v", fallbackCalls)
	}
	failedTask, _ := srv.store.GetTask(ctx, enq.TaskID)
	if failedTask.Status != "failed" || !strings.Contains(failedTask.Detail, "本地 7zz") {
		t.Fatalf("expected failed task detail to mention local 7zz fallback, got %+v", failedTask)
	}

	// 2. Poller failure -> auto fallback to local 7zz.
	pollTask, _ := srv.store.CreateTask(ctx, storage.Task{
		Kind:      "extract",
		SourceURI: "pc-pollfail|fid-99|cid-100|2026-12-10|bark",
		Identity:  "ext-pollfail",
		Title:     "云端解压：pollfail.rar",
		Status:    "failed",
		Stage:     "extract_poll",
		Detail:    "115 云端解压失败，请检查密码或改用本地解压",
	})
	srv.onPollerTaskEvent(ctx, worker.TaskItem{
		ID:        pollTask.ID,
		Kind:      "extract",
		Title:     pollTask.Title,
		Status:    "failed",
		Stage:     "extract_poll",
		SourceURI: pollTask.SourceURI,
	}, "failed", pollTask.Detail)
	if len(fallbackCalls) != 2 || fallbackCalls[1].Pickcode != "pc-pollfail" {
		t.Fatalf("expected poller failure to trigger local fallback, got %+v", fallbackCalls)
	}

	// 3. Single resume endpoint requeues failed cloud extract task.
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/tasks/%d/resume", enq.TaskID), nil)
	req.SetPathValue("id", fmt.Sprintf("%d", enq.TaskID))
	rec := httptest.NewRecorder()
	srv.handleResumeTask(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on handleResumeTask, got %d body=%s", rec.Code, rec.Body.String())
	}
	requeued, _ := srv.store.GetTask(ctx, enq.TaskID)
	if requeued.Status != "queued" || requeued.Stage != "cloud_extract_queue" {
		t.Fatalf("expected task requeued, got %+v", requeued)
	}

	// 4. Batch retry-failed requeues remaining failed cloud extract task (pollTask).
	retried, failed, code, err := srv.retryFailedTasks(ctx)
	if err != nil || code != http.StatusOK || retried != 1 || failed != 0 {
		t.Fatalf("expected batch retry retried=1 failed=0 code=200 err=nil, got retried=%d failed=%d code=%d err=%v", retried, failed, code, err)
	}
	pollAfter, _ := srv.store.GetTask(ctx, pollTask.ID)
	if pollAfter.Status != "queued" || pollAfter.Stage != "cloud_extract_queue" || pollAfter.Identity != "" {
		t.Fatalf("expected pollTask requeued and identity cleared, got %+v", pollAfter)
	}
}

type fakeCloudDirOps struct {
	dirs        map[string][]p115.CloudFile
	renamedFID  string
	renamedTo   string
	movedFrom   string
	movedFIDs   []string
	movedTo     string
	deletedFrom string
	deletedFIDs []string
}

func (f *fakeCloudDirOps) Files(_ context.Context, cid string, _ int) (p115.FilePage, error) {
	return p115.FilePage{Files: f.dirs[cid]}, nil
}
func (f *fakeCloudDirOps) Rename(_ context.Context, _ string, fid, newName string) error {
	f.renamedFID = fid
	f.renamedTo = newName
	return nil
}
func (f *fakeCloudDirOps) BatchMove(_ context.Context, sourceCID string, fids []string, targetCID string) error {
	f.movedFrom = sourceCID
	f.movedFIDs = append([]string(nil), fids...)
	f.movedTo = targetCID
	f.dirs[sourceCID] = nil
	return nil
}
func (f *fakeCloudDirOps) BatchDelete(_ context.Context, sourceCID string, fids []string) error {
	f.deletedFrom = sourceCID
	f.deletedFIDs = append([]string(nil), fids...)
	return nil
}
func (f *fakeCloudDirOps) InvalidateDirCache(_ ...string) {}

func TestSquashCloudExtractRootAndSkipIfDone(t *testing.T) {
	srv := newTestServer(t, t.TempDir(), t.TempDir())
	ctx := context.Background()

	// 1. Nested 2-level single wrapper dirs -> moves inner items to rootCID and deletes outer shell.
	ops := &fakeCloudDirOps{
		dirs: map[string][]p115.CloudFile{
			"root-1":  {{FID: "shell-1", Name: "wrapper1", IsDir: true}},
			"shell-1": {{FID: "shell-2", Name: "wrapper2", IsDir: true}},
			"shell-2": {
				{FID: "vid-1", Name: "a.mp4", IsDir: false},
				{FID: "vid-2", Name: "b.jpg", IsDir: false},
			},
		},
	}
	moved, err := srv.squashCloudExtractRootWithOps(ctx, ops, "root-1", "云端解压：demo.zip")
	if err != nil || moved != 2 {
		t.Fatalf("expected 2 moved items, got moved=%d err=%v", moved, err)
	}
	if ops.movedFrom != "shell-2" || ops.movedTo != "root-1" || len(ops.movedFIDs) != 2 {
		t.Fatalf("unexpected BatchMove call: from=%s to=%s fids=%v", ops.movedFrom, ops.movedTo, ops.movedFIDs)
	}
	if ops.deletedFrom != "root-1" || len(ops.deletedFIDs) != 1 || ops.deletedFIDs[0] != "shell-1" {
		t.Fatalf("unexpected BatchDelete call: from=%s fids=%v", ops.deletedFrom, ops.deletedFIDs)
	}

	// 2. Root with 1 dir + 1 loose file -> must NOT squash.
	opsMixed := &fakeCloudDirOps{
		dirs: map[string][]p115.CloudFile{
			"root-2": {
				{FID: "sub-1", Name: "sub", IsDir: true},
				{FID: "file-1", Name: "readme.txt", IsDir: false},
			},
		},
	}
	moved2, err := srv.squashCloudExtractRootWithOps(ctx, opsMixed, "root-2", "云端解压：mixed.zip")
	if err != nil || moved2 != 0 || opsMixed.movedTo != "" || len(opsMixed.deletedFIDs) != 0 {
		t.Fatalf("expected no squash for mixed root, got moved=%d err=%v ops=%+v", moved2, err, opsMixed)
	}

	// 3. SkipIfDone skips already-done pickcode for Bark/auto triggers, while manual still allows re-extract.
	srv.cloudExtractSubmitter = func(_ context.Context, p cloudExtractParams) (cloudExtractSubmitResult, error) {
		return cloudExtractSubmitResult{
			ExtractID: "ext-" + p.Pickcode,
			SourceURI: buildCloudExtractSourceMeta(p.Pickcode, p.FID, p.SourceCID, "", p.Trigger),
			TargetCID: "root-done",
			DetailMsg: "ok",
		}, nil
	}
	doneTask, _ := srv.store.CreateTask(ctx, storage.Task{
		Kind:      "extract",
		SourceURI: "pc-done|fid-1|cid-1|2026-12-10|bark",
		Identity:  "ext-done",
		Title:     "云端解压：done.zip",
		Status:    "done",
		Stage:     "done",
		TargetCID: "root-done",
	})
	autoRes, err := srv.enqueueCloudExtract(ctx, cloudExtractParams{
		Pickcode:   "pc-done",
		FileName:   "done.zip",
		Trigger:    "bark",
		SkipIfDone: true,
	})
	if err != nil || !autoRes.Deduped || autoRes.TaskID != doneTask.ID {
		t.Fatalf("expected SkipIfDone to dedup completed task #%d, got %+v err=%v", doneTask.ID, autoRes, err)
	}
	manualRes, err := srv.enqueueCloudExtract(ctx, cloudExtractParams{
		Pickcode:   "pc-done",
		FileName:   "done.zip",
		Trigger:    "manual",
		SkipIfDone: false,
	})
	if err != nil || manualRes.Deduped || manualRes.TaskID == doneTask.ID {
		t.Fatalf("expected manual extract to allow re-extracting done pickcode, got %+v err=%v", manualRes, err)
	}
}
