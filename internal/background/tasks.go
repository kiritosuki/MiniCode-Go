package background

import (
	"fmt"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/kirito/minicode-go/internal/tool"
)

type record struct {
	tool.BackgroundTask
	CWD string
}

var (
	mu    sync.Mutex
	tasks = map[string]record{}
)

func Register(command string, pid int, cwd string) *tool.BackgroundTask {
	mu.Lock()
	defer mu.Unlock()
	task := tool.BackgroundTask{
		TaskID:    fmt.Sprintf("shell_%x", time.Now().UnixNano()),
		Type:      "local_bash",
		Command:   command,
		PID:       pid,
		Status:    "running",
		StartedAt: time.Now().UnixMilli(),
	}
	tasks[task.TaskID] = record{BackgroundTask: task, CWD: cwd}
	return &task
}

func List() []tool.BackgroundTask {
	mu.Lock()
	defer mu.Unlock()
	out := make([]tool.BackgroundTask, 0, len(tasks))
	for id, rec := range tasks {
		rec.BackgroundTask = refresh(rec.BackgroundTask)
		tasks[id] = rec
		out = append(out, rec.BackgroundTask)
	}
	return out
}

func Get(taskID string) (tool.BackgroundTask, bool) {
	mu.Lock()
	defer mu.Unlock()
	rec, ok := tasks[taskID]
	if !ok {
		return tool.BackgroundTask{}, false
	}
	rec.BackgroundTask = refresh(rec.BackgroundTask)
	tasks[taskID] = rec
	return rec.BackgroundTask, true
}

func Stop(taskID string) (tool.BackgroundTask, bool, error) {
	mu.Lock()
	rec, ok := tasks[taskID]
	mu.Unlock()
	if !ok {
		return tool.BackgroundTask{}, false, nil
	}
	if rec.Status == "running" {
		if err := killProcessGroup(rec.PID); err != nil {
			return rec.BackgroundTask, true, err
		}
		rec.Status = "completed"
	}
	mu.Lock()
	tasks[taskID] = rec
	mu.Unlock()
	return rec.BackgroundTask, true, nil
}

func refresh(task tool.BackgroundTask) tool.BackgroundTask {
	if task.Status != "running" {
		return task
	}
	process, err := os.FindProcess(task.PID)
	if err != nil || process == nil {
		task.Status = "failed"
		return task
	}
	// signal 0 不会真正发送信号，只用于检查进程是否仍然存在。
	if err := process.Signal(syscall.Signal(0)); err != nil {
		task.Status = "completed"
	}
	return task
}

func killProcessGroup(pid int) error {
	if pid <= 0 {
		return nil
	}
	if err := syscall.Kill(-pid, syscall.SIGTERM); err == nil {
		return nil
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return process.Kill()
}
