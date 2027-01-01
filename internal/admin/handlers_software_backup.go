package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// softwareOpMu holds a *sync.Mutex per instance name. A backup stops the
// software for a while; an update starting then would take it for stopped by
// the operator and leave it down.
var softwareOpMu sync.Map

func softwareOpLock(name string) *sync.Mutex {
	mu, _ := softwareOpMu.LoadOrStore(name, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

func lockSoftware(name string) (unlock func()) {
	mu := softwareOpLock(name)
	mu.Lock()
	return mu.Unlock
}

// tryLockSoftware answers 409 when another operation on the instance runs.
func tryLockSoftware(w http.ResponseWriter, name string) (unlock func(), ok bool) {
	mu := softwareOpLock(name)
	if !mu.TryLock() {
		jsonError(w, "another operation on "+name+" is still running; try again when it has finished", http.StatusConflict)
		return nil, false
	}
	return mu.Unlock, true
}

func (s *Server) handleSoftwareBackup(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	inst, err := loadSoftwareInstance(r.PathValue("name"))
	if err != nil {
		jsonError(w, err.Error(), http.StatusNotFound)
		return
	}
	unlock, ok := tryLockSoftware(w, inst.Name)
	if !ok {
		return
	}
	defer unlock()
	resp, err := createSoftwareBackup(inst)
	if err != nil {
		s.recordAuditR(r, "software.backup", inst.Name, false)
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.recordAuditR(r, "software.backup", inst.Name, true)
	jsonResponse(w, resp)
}

func (s *Server) handleSoftwareBackupAll(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	items, err := listSoftwareInstances()
	if err != nil {
		jsonError(w, "list software: "+err.Error(), http.StatusInternalServerError)
		return
	}
	resp := softwareBackupAllResponse{Status: "created", Total: len(items)}
	for _, inst := range items {
		unlock := lockSoftware(inst.Name)
		item, err := createSoftwareBackup(inst)
		unlock()
		if err != nil {
			item.Status = "failed"
			item.Name = inst.Name
			item.Output = err.Error()
			resp.Failed++
			resp.Status = "completed_with_errors"
		} else if item.Status == "skipped" {
			resp.Skipped++
		} else {
			resp.Created++
		}
		resp.Files = append(resp.Files, item.Files...)
		resp.Items = append(resp.Items, item)
	}
	if len(items) == 0 {
		resp.Status = "skipped"
	}
	s.recordAuditR(r, "software.backup_all", fmt.Sprintf("%d created, %d skipped, %d failed", resp.Created, resp.Skipped, resp.Failed), resp.Failed == 0)
	jsonResponse(w, resp)
}

const softwareBackupImage = "alpine:3.20"

// errSoftwareNotRestarted means that the backup is complete but the software
// that was stopped for it did not start again.
var errSoftwareNotRestarted = errors.New("the backup was created, but the software could not be started again")

// createSoftwareBackup archives the instance's volumes and leaves the software
// running or stopped as it found it.
func createSoftwareBackup(inst softwareInstance) (softwareBackupResponse, error) {
	resp, resume, err := createSoftwareBackupStopped(inst)
	out, startErr := resume()
	resp.Output += out
	if startErr != nil {
		if err == nil {
			return resp, fmt.Errorf("%w: %w\n%s", errSoftwareNotRestarted, startErr, out)
		}
		err = fmt.Errorf("%w\nstarting %s again also failed: %w\n%s", err, inst.Name, startErr, out)
	}
	return resp, err
}

// createSoftwareBackupStopped stops running software and archives its volumes.
// They were read while the software wrote to them, and a database's files copied
// one after another do not fit together (F73451). The caller must call resume,
// which starts the software again if this stopped it, or remove the software.
func createSoftwareBackupStopped(inst softwareInstance) (_ softwareBackupResponse, resume func() (string, error), err error) {
	resume = func() (string, error) { return "", nil }
	if len(collectSoftwareVolumeKeys(inst)) == 0 {
		return softwareBackupResponse{Status: "skipped", Name: inst.Name, Files: []string{}}, resume, nil
	}
	var stopOut string
	if st := softwareComposeStatus(inst); st == "running" || st == "restarting" {
		// Fetched first, so the software is not down for the download.
		if _, err := runSoftwareDocker("image", "inspect", softwareBackupImage); err != nil {
			if out, err := runSoftwareDocker("pull", softwareBackupImage); err != nil {
				return softwareBackupResponse{Name: inst.Name}, resume, fmt.Errorf("pull %s failed: %w\n%s", softwareBackupImage, err, out)
			}
		}
		before, _ := os.ReadFile(inst.ComposeFile)
		resume = func() (string, error) {
			// "start" keeps the containers: "up" would also move them to a newer
			// image. It is needed when the file was changed meanwhile (a domain
			// connected to stopped software).
			if now, err := os.ReadFile(inst.ComposeFile); err == nil && !bytes.Equal(now, before) {
				return runSoftwareCompose(inst, "up", "-d")
			}
			return runSoftwareCompose(inst, "start")
		}
		if stopOut, err = runSoftwareCompose(inst, "stop"); err != nil {
			return softwareBackupResponse{Name: inst.Name}, resume, fmt.Errorf("docker compose stop before backup failed: %w\n%s", err, stopOut)
		}
	}
	resp, err := archiveSoftwareVolumes(inst)
	resp.Output = stopOut + resp.Output
	return resp, resume, err
}

func archiveSoftwareVolumes(inst softwareInstance) (softwareBackupResponse, error) {
	backupDir := filepath.Join(softwareBackupRoot, inst.Name)
	if err := os.MkdirAll(backupDir, 0700); err != nil {
		return softwareBackupResponse{Name: inst.Name}, fmt.Errorf("create backup directory: %w", err)
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	resp := softwareBackupResponse{Status: "created", Name: inst.Name}
	for _, key := range collectSoftwareVolumeKeys(inst) {
		volume := softwareVolumeName(inst, key)
		fileName := sanitizeSoftwareName(inst.Name) + "-" + sanitizeSoftwareName(key) + "-" + stamp + ".tar.gz"
		out, err := runSoftwareDocker("run", "--rm",
			"-v", volume+":/data:ro",
			"-v", backupDir+":/backup",
			softwareBackupImage,
			// Under a name that is not a backup's until the archive is complete:
			// a failed run left a truncated file that was listed as one (F73000).
			"sh", "-c", "tar -czf /backup/"+fileName+".partial -C /data . && mv /backup/"+fileName+".partial /backup/"+fileName)
		resp.Output += out
		if err != nil {
			_ = os.Remove(filepath.Join(backupDir, fileName+".partial"))
			return resp, fmt.Errorf("backup volume %s failed: %w\n%s", volume, err, out)
		}
		resp.Files = append(resp.Files, filepath.Join(backupDir, fileName))
	}
	return resp, nil
}

// replaceRemovedSoftwareImage moves software installed by an older release off an
// image that no registry serves any more, so that it can be updated again. undo
// puts the old one back: the host still has it, and the software runs with it.
func replaceRemovedSoftwareImage(inst softwareInstance) (undo func(), err error) {
	undo = func() {}
	if inst.TemplateID != "minio" {
		return undo, nil
	}
	old, err := os.ReadFile(inst.ComposeFile)
	if err != nil {
		return undo, err
	}
	now := bytes.Replace(old, []byte("image: minio/minio:latest\n"), []byte("image: pgsty/silo:latest\n"), 1)
	if bytes.Equal(now, old) {
		return undo, nil
	}
	if err := atomicWriteFile(inst.ComposeFile, now, 0600); err != nil {
		return undo, err
	}
	return func() { _ = atomicWriteFile(inst.ComposeFile, old, 0600) }, nil
}

func updateSoftwareInstance(inst softwareInstance) (softwareUpdateResponse, error) {
	up := []string{"up", "-d", "--remove-orphans"}
	if softwareComposeStatus(inst) == "stopped" {
		// Stopped by the operator: updated, but not started (F73376).
		up = []string{"up", "--no-start", "--remove-orphans"}
	}
	backup, err := createSoftwareBackup(inst)
	// The update's own "up" starts it, with the error if that fails too.
	if err != nil && !errors.Is(err, errSoftwareNotRestarted) {
		return softwareUpdateResponse{Name: inst.Name, Status: "failed"}, fmt.Errorf("backup before update failed: %w", err)
	}
	resp := softwareUpdateResponse{
		Status:       "updated",
		Name:         inst.Name,
		BackupStatus: backup.Status,
		BackupFiles:  backup.Files,
		Output:       backup.Output,
	}
	undoImage, err := replaceRemovedSoftwareImage(inst)
	if err != nil {
		return resp, fmt.Errorf("replace the removed image: %w", err)
	}
	pullOut, err := runSoftwareComposeEnsuringInstalled(inst, "pull")
	resp.PullOutput = pullOut
	resp.Output += pullOut
	if err != nil {
		undoImage()
		return resp, fmt.Errorf("docker compose pull failed: %w\n%s", err, pullOut)
	}
	upOut, err := runSoftwareComposeEnsuringInstalled(inst, up...)
	resp.UpOutput = upOut
	resp.Output += upOut
	if err != nil {
		return resp, fmt.Errorf("docker compose up failed after pull: %w\n%s", err, upOut)
	}
	return resp, nil
}

func (s *Server) handleSoftwareBackupList(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	inst, err := loadSoftwareInstance(r.PathValue("name"))
	if err != nil {
		jsonError(w, err.Error(), http.StatusNotFound)
		return
	}
	items, err := listSoftwareBackups(inst)
	if err != nil {
		jsonError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	jsonResponse(w, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) handleSoftwareBackupDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) || !s.requirePin(w, r) {
		return
	}
	inst, err := loadSoftwareInstance(r.PathValue("name"))
	if err != nil {
		jsonError(w, err.Error(), http.StatusNotFound)
		return
	}
	backupPath, _, err := resolveSoftwareBackupPath(inst, r.PathValue("backup"))
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := os.Remove(backupPath); err != nil {
		if os.IsNotExist(err) {
			jsonError(w, "backup not found", http.StatusNotFound)
			return
		}
		s.recordAuditR(r, "software.backup.delete", inst.Name+"/"+filepath.Base(backupPath), false)
		jsonError(w, "delete backup: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.recordAuditR(r, "software.backup.delete", inst.Name+"/"+filepath.Base(backupPath), true)
	jsonResponse(w, map[string]string{"status": "deleted", "name": inst.Name, "backup": filepath.Base(backupPath)})
}

func (s *Server) handleSoftwareRestore(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) || !s.requirePin(w, r) {
		return
	}
	inst, err := loadSoftwareInstance(r.PathValue("name"))
	if err != nil {
		jsonError(w, err.Error(), http.StatusNotFound)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req softwareRestoreRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	backupPath, volumeKey, err := resolveSoftwareBackupPath(inst, req.Backup)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if _, err := os.Stat(backupPath); err != nil {
		jsonError(w, "backup not found: "+err.Error(), http.StatusNotFound)
		return
	}
	unlock, ok := tryLockSoftware(w, inst.Name)
	if !ok {
		return
	}
	defer unlock()
	volume := softwareVolumeName(inst, volumeKey)
	detail := inst.Name + "/" + filepath.Base(backupPath)
	up := []string{"up", "-d"}
	if softwareComposeStatus(inst) == "stopped" {
		up = []string{"up", "--no-start"} // stopped by the operator: stays so (F73412)
	}
	var output strings.Builder
	if out, err := runSoftwareComposeEnsuringInstalled(inst, "stop"); err != nil {
		s.recordAuditR(r, "software.restore", detail, false)
		jsonError(w, "docker compose stop failed: "+err.Error()+"\n"+out, http.StatusInternalServerError)
		return
	} else {
		output.WriteString(out)
	}
	backupDir := filepath.Dir(backupPath)
	backupName := filepath.Base(backupPath)
	out, err := runSoftwareDocker("run", "--rm",
		"-v", volume+":/data",
		"-v", backupDir+":/backup:ro",
		softwareBackupImage,
		// Test-read the archive first: a truncated or corrupt backup must fail
		// before the live volume is wiped, not after (F4710).
		"sh", "-c", "tar -tzf /backup/"+backupName+" >/dev/null && { rm -rf /data/* /data/.[!.]* /data/..?* 2>/dev/null || true; tar -xzf /backup/"+backupName+" -C /data; }")
	output.WriteString(out)
	if err != nil {
		message := "restore volume " + volume + " failed: " + err.Error() + "\n" + out
		s.recordAuditR(r, "software.restore", detail, false)
		// The service was stopped before validating/extracting the archive.
		// Always attempt to bring it back after a restore failure; in the
		// common corrupt-archive case the live volume was never touched and
		// leaving the application stopped turns a rejected backup into downtime.
		restartOut, restartErr := runSoftwareComposeEnsuringInstalled(inst, up...)
		output.WriteString(restartOut)
		if restartErr != nil {
			message += "\ndocker compose up also failed: " + restartErr.Error() + "\n" + restartOut
		}
		jsonError(w, message, http.StatusInternalServerError)
		return
	}
	if out, err := runSoftwareComposeEnsuringInstalled(inst, up...); err != nil {
		s.recordAuditR(r, "software.restore", detail, false)
		jsonError(w, "docker compose up failed after restore: "+err.Error()+"\n"+out, http.StatusInternalServerError)
		return
	} else {
		output.WriteString(out)
	}
	s.recordAuditR(r, "software.restore", detail, true)
	jsonResponse(w, map[string]string{"status": "restored", "name": inst.Name, "volume": volume, "output": output.String()})
}

func (s *Server) handleSoftwareDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if !s.requirePin(w, r) {
		return
	}
	inst, err := loadSoftwareInstance(r.PathValue("name"))
	if err != nil {
		jsonError(w, err.Error(), http.StatusNotFound)
		return
	}
	unlock, ok := tryLockSoftware(w, inst.Name)
	if !ok {
		return
	}
	defer unlock()
	removeVolumes := r.URL.Query().Get("volumes") == "true"
	var backup softwareBackupResponse
	resume := func() (string, error) { return "", nil }
	if removeVolumes {
		backup, resume, err = createSoftwareBackupStopped(inst)
		if err != nil {
			if out, startErr := resume(); startErr != nil {
				err = fmt.Errorf("%w\nstarting %s again also failed: %w\n%s", err, inst.Name, startErr, out)
			}
			s.recordAuditR(r, "software.delete", inst.Name, false)
			jsonError(w, "backup before volume removal failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	args := []string{"down", "--remove-orphans"}
	if removeVolumes {
		args = append(args, "-v")
	}
	out, err := runSoftwareComposeEnsuringInstalled(inst, args...)
	if err != nil {
		if !removeVolumes && isSoftwareComposeMissing(err) {
			if rmErr := s.removeSoftwareInstanceRecord(inst); rmErr != nil {
				s.recordAuditR(r, "software.delete", inst.Name, false)
				jsonError(w, "remove software metadata: "+rmErr.Error(), http.StatusInternalServerError)
				return
			}
			s.recordAuditR(r, "software.delete", inst.Name, true)
			jsonResponse(w, map[string]any{
				"status": "deleted",
				"name":   inst.Name,
				"output": strings.TrimSpace("Compose was not available, so UWAS removed the failed software record and left any Docker resources untouched.\n" + out),
			})
			return
		}
		if startOut, startErr := resume(); startErr != nil {
			out += "\nstarting it again also failed: " + startErr.Error() + "\n" + startOut
		}
		s.recordAuditR(r, "software.delete", inst.Name, false)
		jsonError(w, "docker compose down failed: "+err.Error()+"\n"+out, http.StatusInternalServerError)
		return
	}
	if err := s.removeSoftwareInstanceRecord(inst); err != nil {
		s.recordAuditR(r, "software.delete", inst.Name, false)
		jsonError(w, "remove software metadata: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.recordAuditR(r, "software.delete", inst.Name, true)
	resp := map[string]any{"status": "deleted", "name": inst.Name, "output": out}
	if removeVolumes {
		resp["backup_status"] = backup.Status
		resp["backup_files"] = backup.Files
	}
	jsonResponse(w, resp)
}

// removeSoftwareInstanceRecord removes the instance directory and detaches its
// proxy domain under softwareDomainMu. The domain is re-read from metadata so
// a domain connected while `compose down` ran is detached too, not orphaned.
func (s *Server) removeSoftwareInstanceRecord(inst softwareInstance) error {
	softwareDomainMu.Lock()
	defer softwareDomainMu.Unlock()
	if cur, err := loadSoftwareInstance(inst.Name); err == nil {
		inst.Domain = cur.Domain
	}
	if err := removeSoftwareInstanceDir(inst); err != nil {
		return err
	}
	if inst.Domain != "" {
		s.detachSoftwareDomain(inst.Domain, inst.HostPort)
	}
	return nil
}
