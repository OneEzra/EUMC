package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const taskName = "Video Security Lookup weekly cleanup"

// runCleanup removes the video files of incidents past their delete date (unless kept).
// It keeps summary.html, snapshots and the log copy, so a small record remains.
// Safety: only files the app itself exported, only inside folders that carry this incident's
// marker file, only under the export root. Never Blue Iris storage, never copies elsewhere.
func (a *App) runCleanup(ctx context.Context) (int, error) {
	root, err := filepath.Abs(a.settings().ExportRoot)
	if err != nil {
		return 0, err
	}
	now := time.Now().UnixMilli()
	removed := 0
	var errs []string
	for _, in := range a.store.List() {
		if in.Folder == "" || in.Keep || in.VideoRemoved || in.DeleteAfter == 0 || now < in.DeleteAfter {
			continue
		}
		if err := checkManagedFolder(root, in.Folder, in.ID); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", in.Folder, err))
			continue
		}
		var deleted []string
		for _, m := range in.Moments {
			for _, rel := range m.Files {
				p := filepath.Join(in.Folder, rel)
				if !isInside(in.Folder, p) {
					continue
				}
				if err := os.Remove(p); err == nil {
					deleted = append(deleted, rel)
				} else if !errors.Is(err, os.ErrNotExist) {
					errs = append(errs, err.Error())
				}
			}
		}
		updated, err := a.store.Update(in.ID, func(p *Incident) error { p.VideoRemoved = true; return nil })
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		a.store.Log("cleanup", &updated, fmt.Sprintf("removed %d video file(s) after %d days; summary and snapshots kept", len(deleted), a.settings().RetentionDays))
		_ = a.writeIncidentExtras(ctx, &updated)
		removed++
	}
	if len(errs) > 0 {
		return removed, errors.New(strings.Join(errs, "; "))
	}
	return removed, nil
}

func isInside(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

func checkManagedFolder(root, folder, id string) error {
	abs, err := filepath.Abs(folder)
	if err != nil {
		return err
	}
	if !isInside(root, abs) {
		return errors.New("folder is outside the export folder; skipped")
	}
	b, err := os.ReadFile(filepath.Join(abs, markerFile))
	if err != nil || strings.TrimSpace(string(b)) != id {
		return errors.New("marker file missing or does not match; skipped")
	}
	return nil
}

// installCleanupTask registers a weekly Windows scheduled task (Thursday 2:00 a.m.)
// that runs this exe with the "cleanup" argument and exits.
func installCleanupTask() (string, error) {
	if runtime.GOOS != "windows" {
		return "", errors.New("the weekly cleanup task can only be set up on Windows")
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	out, err := exec.Command("schtasks", "/Create", "/F", "/TN", taskName,
		"/TR", fmt.Sprintf(`"%s" cleanup`, exe), "/SC", "WEEKLY", "/D", "THU", "/ST", "02:00").CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("schtasks failed: %s", strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func cleanupTaskInstalled() bool {
	if runtime.GOOS != "windows" {
		return false
	}
	return exec.Command("schtasks", "/Query", "/TN", taskName).Run() == nil
}
