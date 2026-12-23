package remote

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func syncActiveTasks(p workspace.Paths, remoteDir string, cfg settings.Config, st *syncState, activeCache map[string]bool, now int64, tasks []workspace.Task) error {
	if tasks == nil {
		var err error
		tasks, err = workspace.List(p)
		if err != nil {
			return err
		}
	}
	views := workspace.ViewsForStyle(cfg.ViewStyle)
	activeIndexes := make([]int, 0, 16)
	activeStems := map[string]int{}
	for i := range tasks {
		t := &tasks[i]
		if remoteGroupFor(views, t.Status, t.Meta.Fault) == "" {
			continue
		}
		activeIndexes = append(activeIndexes, i)
		activeStems[baseTaskStem(t)] = 0
	}
	if len(activeStems) > 0 {
		for i := range tasks {
			name := baseTaskStem(&tasks[i])
			if _, ok := activeStems[name]; ok {
				activeStems[name]++
			}
		}
	}
	activeIDs := make(map[string]bool, len(activeIndexes))
	var errs []error
	for _, i := range activeIndexes {
		task := tasks[i]
		group := remoteGroupFor(views, task.Status, task.Meta.Fault)
		activeIDs[task.ID] = true
		rel := filepath.ToSlash(filepath.Join(group, remoteStem(task, activeStems)+".md"))
		if err := syncOneTask(p, remoteDir, task, rel, cfg, st, activeCache, now); err != nil {
			errs = append(errs, err)
		}
	}
	for id, rec := range st.Tasks {
		if activeIDs[id] {
			continue
		}
		if rec.RelPath == "" || removeIfUnmodifiedOrTaken(filepath.Join(remoteDir, filepath.FromSlash(rec.RelPath)), rec.RemoteHash, rec.TakenHash, remoteDir) {
			delete(st.Tasks, id)
		}
	}
	return errors.Join(errs...)
}

func syncOneTask(p workspace.Paths, remoteDir string, task workspace.Task, desiredRel string, cfg settings.Config, st *syncState, activeCache map[string]bool, now int64) error {
	rawReceipt, err := os.ReadFile(filepath.Join(task.Path, "receipt.md"))
	if err != nil {
		return nil
	}
	localHash := hashBytes(rawReceipt)
	rec := st.Tasks[task.ID]
	currentRel := rec.RelPath
	if currentRel == "" {
		currentRel = desiredRel
	}
	currentPath := filepath.Join(remoteDir, filepath.FromSlash(currentRel))
	if ingested, err := consumeRemoteTaskEdits(remoteDir, currentPath, task, cfg, &rec, now); err != nil {
		return err
	} else if ingested {
		st.Tasks[task.ID] = rec
		return nil
	}
	if hasUnconsumedDraft(currentPath, rec) {
		return nil
	}
	if shouldThrottleDoing(task.Status, rec, desiredRel, cfg, now) {
		return nil
	}
	mirrored := mirrorTaskFiles(p, task, string(rawReceipt), remoteDir, cfg, st, activeCache, now)
	desiredContent := appendReceiptControls(mirrored, cfg.Remote.EffectiveSubmitMode())
	desiredRemoteHash := hashString(desiredContent)
	if !needsRemoteWrite(currentPath, rec, desiredRel, localHash, desiredRemoteHash) {
		return nil
	}
	desiredPath := filepath.Join(remoteDir, filepath.FromSlash(desiredRel))
	if err := workspace.AtomicWrite(desiredPath, []byte(desiredContent), 0600); err != nil {
		return err
	}
	if rec.RelPath != "" && rec.RelPath != desiredRel {
		_ = os.Remove(filepath.Join(remoteDir, filepath.FromSlash(rec.RelPath)))
	}
	shouldNotify := st.Initialized && (rec.Status != task.Status || (rec.LocalHash != "" && rec.LocalHash != localHash))
	st.Tasks[task.ID] = fileRecord{
		RelPath: desiredRel, LocalHash: localHash, RemoteHash: desiredRemoteHash,
		Status: task.Status, LastWrittenAt: now,
	}
	if shouldNotify {
		if payload, ok := pushTaskReadyPayload(cfg.Language, remoteDir, desiredRel, displayTaskName(task), task.Status, task.Meta.Fault, string(rawReceipt)); ok {
			notifyPushAsync(cfg, payload)
		}
	}
	return nil
}

func consumeRemoteTaskEdits(remoteDir, remotePath string, task workspace.Task, cfg settings.Config, rec *fileRecord, now int64) (bool, error) {
	candidates := append([]string{remotePath}, findConflictCopies(remotePath)...)
	for i, cand := range candidates {
		isConflict := i > 0
		data, ready, err := readRemoteFile(cand)
		if err != nil || !ready {
			continue
		}
		h := hashBytes(data)
		if h == rec.RemoteHash || h == rec.TakenHash {
			if isConflict && h == rec.RemoteHash {
				_ = os.Remove(cand)
			}
			continue
		}
		mode := cfg.Remote.EffectiveSubmitMode()
		if mode != "checkbox" && !isQuietFile(cand, cfg.Remote.EffectiveQuietSeconds(), now) {
			continue
		}
		act := parseReceiptReply(string(data), mode)
		if !act.Triggered {
			continue
		}
		answer, err := copyRemoteImages(remoteDir, cand, filepath.Join(task.Path, "attachments"), "attachments/", act.Answer)
		if err != nil {
			return false, err
		}
		if err := workspace.QueueReply(task.Path, answer); err != nil {
			return false, err
		}
		rec.TakenHash = h
		if isConflict {
			_ = os.Remove(cand)
		} else {
			writeReceiptAck(cand, string(data), cfg.Language, act.Action, answer, rec, now)
		}
		notifyPushAsync(cfg, pushAckPayload(cfg.Language, remoteDir, rec.RelPath, displayTaskName(task), act.Action, answer))
		slog.Info("remote reply queued", "task", task.ID, "action", act.Action, "conflict_copy", isConflict)
		return true, nil
	}
	return false, nil
}

func writeReceiptAck(remotePath, raw, lang, action, answer string, rec *fileRecord, now int64) {
	head, _ := workspace.SplitAnswer(normalizeNewlines(raw))
	if head == normalizeNewlines(raw) {
		return
	}
	heading := extractReplyHeadingLine(normalizeNewlines(raw), len(head))
	ts := time.Unix(now, 0).Local().Format("15:04:05")
	ack := formatAckBanner(lang, action, answer, ts)
	acked := strings.TrimRight(head, "\n") + "\n\n" + heading + "\n\n" + ack + "\n"
	if err := workspace.AtomicWrite(remotePath, []byte(acked), 0600); err == nil {
		rec.RemoteHash = hashString(acked)
		rec.TakenHash = rec.RemoteHash
	}
}

func hasUnconsumedDraft(path string, rec fileRecord) bool {
	if rec.RemoteHash == "" {
		return false
	}
	data, ready, err := readRemoteFile(path)
	if err != nil {
		return false
	}
	if !ready {
		// Treat a dataless cloud stub mid-download as protected so we never clobber an inbound mobile edit.
		return true
	}
	h := hashBytes(data)
	return h != rec.RemoteHash && h != rec.TakenHash
}

func shouldThrottleDoing(status string, rec fileRecord, desiredRel string, cfg settings.Config, now int64) bool {
	if status != "running" || rec.Status != "running" || rec.RelPath != desiredRel {
		return false
	}
	return now-rec.LastWrittenAt < int64(cfg.Remote.EffectiveDoingRefreshSeconds())
}

func needsRemoteWrite(currentPath string, rec fileRecord, desiredRel, localHash, desiredRemoteHash string) bool {
	if rec.TakenHash != "" && rec.LocalHash == localHash && rec.RelPath == desiredRel {
		return false
	}
	if rec.RelPath != desiredRel || rec.LocalHash != localHash || rec.RemoteHash != desiredRemoteHash {
		return true
	}
	_, err := os.Stat(currentPath)
	return err != nil
}

func findConflictCopies(remotePath string) []string {
	dir := filepath.Dir(remotePath)
	baseStem := strings.TrimSuffix(filepath.Base(remotePath), ".md")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() == filepath.Base(remotePath) {
			continue
		}
		if stem, ok := conflictBaseStem(entry.Name()); ok && stem == baseStem {
			out = append(out, filepath.Join(dir, entry.Name()))
		}
	}
	return out
}

func remoteGroupFor(v workspace.ViewNames, status, fault string) string {
	switch status {
	case "needs-you", "your-todo":
		return v.Action
	case "running":
		return v.Doing
	case "review":
		return v.Done
	case "later":
		return v.Later
	case "closed":
		return ""
	default:
		if fault != "" {
			return v.Action
		}
		return ""
	}
}

func baseTaskStem(t *workspace.Task) string {
	if workspace.SafeID(t.Meta.Title) {
		return t.Meta.Title
	}
	return t.ID
}

func displayTaskName(t workspace.Task) string {
	if workspace.SafeID(t.Meta.Title) {
		return t.Meta.Title
	}
	return t.ID
}

func remoteStem(t workspace.Task, counts map[string]int) string {
	name := t.ID
	if workspace.SafeID(t.Meta.Title) {
		name = t.Meta.Title
	}
	if counts[name] > 1 {
		name += "-" + t.ID
	}
	if t.Meta.Fault != "" {
		name = "error-" + name
	}
	return name
}
