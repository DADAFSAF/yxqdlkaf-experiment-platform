package executor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

type object = map[string]any
type engineTask struct {
	target          contract.WorkloadTarget
	name, uid       string
	boundary        func(func() error) error
	removalAccepted bool
}

func (t engineTask) jobs() string { return "/apis/batch/v1/namespaces/" + t.target.Namespace + "/jobs" }
func (t engineTask) pods() string { return "/api/v1/namespaces/" + t.target.Namespace + "/pods" }
func (t engineTask) resource() string {
	if t.target.Mode == "docker" {
		return "/containers/" + t.uid
	}
	return t.jobs() + "/" + t.name
}

// Each operation uses the configured local socket, no ambient proxy,
// redirects or connection reuse that could replay an uncertain mutation.
func (t engineTask) request(ctx context.Context, method, path string, body any, consume func(io.Reader) error) (int, error) {
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", t.target.Socket)
	}}
	client := http.Client{Transport: tr, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if strings.Contains(path, "follow=true") {
		client.Timeout = 0
		tr.ResponseHeaderTimeout = 5 * time.Second
	}
	var r io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		r = bytes.NewReader(data)
	}
	if t.target.Mode == "docker" {
		path = "/v1.45" + path
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, r)
	if err != nil {
		return 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	var res *http.Response
	// Docker create only allocates a stopped container. The actual start
	// and Job creation must enter Runtime's gate at the write boundary.
	if method == "POST" && t.boundary != nil && (t.target.Mode == "k8s" || strings.HasSuffix(path, "/start")) {
		conn, e := (&net.Dialer{}).DialContext(ctx, "unix", t.target.Socket)
		if e != nil {
			return 0, errors.Join(contract.ErrEngineUnavailable, e)
		}
		defer conn.Close()
		stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
		defer stop()
		if e = conn.SetDeadline(time.Now().Add(5 * time.Second)); e != nil {
			return 0, e
		}
		req.Close = true
		if e = t.boundary(func() error { return req.Write(conn) }); e != nil {
			return 0, e
		}
		res, err = http.ReadResponse(bufio.NewReader(conn), req)
	} else {
		res, err = client.Do(req)
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return 0, errors.Join(contract.ErrEngineUnavailable, err)
		}
	}
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	// No engine call requests a range. Partial data cannot establish
	// acceptance, rejection, complete logs or absence during cleanup.
	if res.StatusCode == http.StatusPartialContent || len(res.Header.Values("Content-Range")) != 0 {
		return res.StatusCode, ErrProcessUnverified
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		// Only a complete rejection matching this exact create request rules
		// out allocation. Proxy errors and partial responses stay ambiguous.
		if res.StatusCode == http.StatusNotFound && method == http.MethodPost {
			if rejection := t.createRejection(path, res.Body); rejection != nil {
				return res.StatusCode, rejection
			}
		}
		if res.StatusCode == http.StatusNotFound && t.confirmsAbsence(method, path, res.Body) {
			return res.StatusCode, errEngineObjectGone
		}
		return res.StatusCode, fmt.Errorf("workload engine returned HTTP %d", res.StatusCode)
	}
	if method == http.MethodGet && res.StatusCode != http.StatusOK {
		return res.StatusCode, ErrProcessUnverified
	}
	if consume != nil {
		return res.StatusCode, consume(res.Body)
	}
	return res.StatusCode, nil
}

var dockerID = regexp.MustCompile("^[a-f0-9]{64}$")
var engineID = regexp.MustCompile(`^[a-zA-Z0-9-]{1,128}$`)

func (t *engineTask) create(ctx context.Context, p *preparedProcess, seconds int64) error {
	user, group := os.Geteuid(), os.Getegid()
	command := append([]string{"/job/tool"}, p.cmd.Args[1:]...)
	if t.target.Mode == "docker" {
		args := append([]string{"-k", "1s", strconv.FormatInt(seconds, 10) + "s"}, command...)
		body := object{"Image": t.target.Image, "User": fmt.Sprintf("%d:%d", user, group), "WorkingDir": "/job", "Env": p.cmd.Env,
			"Entrypoint": []string{"/usr/bin/timeout"}, "Cmd": args, "Labels": object{"pg-operation": t.name},
			"HostConfig": object{"ReadonlyRootfs": true, "CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges"},
				"Mounts": []object{{"Type": "bind", "Source": p.work, "Target": "/job", "ReadOnly": true}, {"Type": "bind", "Source": p.work + "/outputs", "Target": "/job/outputs"}}}}
		_, err := t.request(ctx, "POST", "/containers/create?name="+t.name, body, t.created)
		return err
	} else {
		env := []object{}
		for _, v := range p.cmd.Env {
			k, val, _ := strings.Cut(v, "=")
			env = append(env, object{"name": k, "value": val})
		}
		container := object{"name": "tool", "image": t.target.Image, "imagePullPolicy": "Never", "command": command, "workingDir": "/job", "env": env,
			"securityContext": object{"runAsUser": user, "runAsGroup": group, "allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": object{"drop": []string{"ALL"}}},
			"volumeMounts":    []object{{"name": "work", "mountPath": "/job", "readOnly": true}, {"name": "work", "mountPath": "/job/outputs", "subPath": "outputs"}}}
		pod := object{"restartPolicy": "Never", "nodeName": t.target.Node, "automountServiceAccountToken": false, "terminationGracePeriodSeconds": 1,
			"volumes": []object{{"name": "work", "hostPath": object{"path": p.work, "type": "Directory"}}}, "containers": []object{container}}
		job := object{"apiVersion": "batch/v1", "kind": "Job", "metadata": object{"name": t.name, "namespace": t.target.Namespace},
			"spec": object{"backoffLimit": 0, "activeDeadlineSeconds": seconds, "template": object{"spec": pod}}}
		_, err := t.request(ctx, "POST", t.jobs(), job, t.created)
		return err
	}
}

// Do not expose an ID until the complete creation response identifies the
// requested job. A sent request with an unreadable reply remains uncertain.
func (t *engineTask) created(body io.Reader) error {
	fields := readEngineFields(body, 2<<20)
	if t.target.Mode == "docker" {
		id := fields.text("Id")
		if !dockerID.MatchString(id) {
			return ErrProcessUnverified
		}
		t.uid = id
		return nil
	}
	meta := engineObject(fields["metadata"])
	id := meta.text("uid")
	if !meta.matches("name", t.name) || !engineID.MatchString(id) ||
		meta["namespace"] != nil && !meta.matches("namespace", t.target.Namespace) ||
		fields["kind"] != nil && !fields.matches("kind", "Job") ||
		fields["apiVersion"] != nil && !fields.matches("apiVersion", "batch/v1") {
		return ErrProcessUnverified
	}
	t.uid = id
	return nil
}

func (t engineTask) status(ctx context.Context) (int, string, bool, error) {
	if t.target.Mode == "docker" {
		var state engineFields
		_, err := t.request(ctx, "GET", t.resource()+"/json", nil, func(body io.Reader) error {
			fields := readEngineFields(body, 2<<20)
			state = engineObject(fields["State"])
			if !fields.matches("Id", t.uid) || state == nil {
				return ErrProcessUnverified
			}
			return nil
		})
		if err != nil {
			return -1, "", false, err
		}
		// Some engine proxies omit Running. If present, it must agree
		// with Status before we follow logs or accept an exit code.
		if running := state["Running"]; running != nil {
			if state.matches("Status", "exited") && string(running) != "false" ||
				state.matches("Status", "running") && string(running) != "true" {
				return -1, "", false, ErrProcessUnverified
			}
		}
		if state.matches("Status", "exited") {
			return engineExit(state["ExitCode"], t.resource()+"/logs?stdout=true&stderr=true")
		}
		if state.matches("Status", "running") {
			return -1, t.resource() + "/logs?stdout=true&stderr=true&follow=true", false, nil
		}
		return -1, "", false, nil
	}
	var pods []json.RawMessage
	_, err := t.request(ctx, "GET", t.pods()+"?labelSelector=batch.kubernetes.io%2Fcontroller-uid%3D"+t.uid, nil, func(r io.Reader) error {
		return readPodList(r, &pods)
	})
	if err != nil || len(pods) == 0 {
		return -1, "", false, err
	}
	if len(pods) != 1 {
		return -1, "", false, ErrProcessUnverified
	}
	return t.podStatus(engineObject(pods[0]))
}

func engineExit(raw json.RawMessage, path string) (int, string, bool, error) {
	var code *int
	if json.Unmarshal(raw, &code) != nil || code == nil || *code < 0 {
		return -1, "", false, ErrProcessUnverified
	}
	return *code, path, true, nil
}

func (t engineTask) podStatus(pod engineFields) (int, string, bool, error) {
	meta := engineObject(pod["metadata"])
	owner := meta.single("ownerReferences")
	name := meta.text("name")
	if !pod.matchesIfPresent("kind", "Pod") || !pod.matchesIfPresent("apiVersion", "v1") ||
		!engineID.MatchString(name) || !owner.matches("uid", t.uid) ||
		!meta.matchesIfPresent("namespace", t.target.Namespace) ||
		!owner.matchesIfPresent("name", t.name) || !owner.matchesIfPresent("kind", "Job") ||
		!owner.matchesIfPresent("apiVersion", "batch/v1") ||
		owner["controller"] != nil && string(owner["controller"]) != "true" {
		return -1, "", false, ErrProcessUnverified
	}
	spec := engineObject(pod["spec"])
	tool := spec.single("containers")
	if !spec.matches("nodeName", t.target.Node) || !spec.matches("restartPolicy", "Never") ||
		!tool.matches("name", "tool") || !tool.matches("image", t.target.Image) || !tool.matches("imagePullPolicy", "Never") {
		return -1, "", false, ErrProcessUnverified
	}
	status := engineObject(pod["status"])
	if pod["status"] == nil || status != nil && status["containerStatuses"] == nil {
		return -1, "", false, nil
	}
	container := status.single("containerStatuses")
	state := engineObject(container["state"])
	if !container.matches("name", "tool") || len(state) != 1 {
		return -1, "", false, ErrProcessUnverified
	}
	log := t.pods() + "/" + name + "/log?container=tool"
	if waiting := engineObject(state["waiting"]); waiting != nil {
		switch waiting.text("reason") {
		case "ErrImageNeverPull", "ErrImagePull", "ImagePullBackOff", "InvalidImageName":
			return -1, "", false, contract.ErrImageUnavailable
		}
		return -1, "", false, nil
	}
	if engineObject(state["running"]) != nil {
		return -1, log + "&follow=true", false, nil
	}
	if end := engineObject(state["terminated"]); end != nil {
		return engineExit(end["exitCode"], log)
	}
	return -1, "", false, ErrProcessUnverified
}

func (t engineTask) logs(ctx context.Context, path string, stdout, stderr io.Writer) error {
	_, err := t.request(ctx, "GET", path, nil, func(r io.Reader) error {
		if t.target.Mode == "k8s" {
			_, err := io.Copy(stdout, r)
			return err
		}
		for {
			var header [8]byte
			if _, err := io.ReadFull(r, header[:]); err != nil {
				if err == io.EOF {
					return nil
				}
				return err
			}
			dst := stdout
			switch header[0] {
			case 1:
			case 2:
				dst = stderr
			default:
				return errors.New("unexpected Docker log stream")
			}
			if _, err := io.CopyN(dst, r, int64(binary.BigEndian.Uint32(header[4:]))); err != nil {
				return err
			}
		}
	})
	return err
}

// Delete only an immutable Docker ID or a Job with a matching UID. An
// accepted foreground deletion is not itself proof of release.
func (t *engineTask) remove(ctx context.Context, work *os.Root) error {
	// A second stop must not race the gap between DELETE and its durable
	// acknowledgement. Lock only this workspace and never queue a stop slot.
	dir, err := work.Open(".")
	if err != nil {
		return errors.Join(ErrProcessUnverified, err)
	}
	defer dir.Close()
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.Join(ErrProcessUnverified, err)
	}
	id, err := readTaskRecord(work, taskID)
	if err != nil || string(id) != t.uid {
		return errors.Join(ErrProcessUnverified, err)
	}
	marker, readErr := readTaskRecord(work, taskRemoving)
	if readErr == nil {
		if string(marker) != t.uid {
			return ErrProcessUnverified
		}
		t.removalAccepted = true
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return readErr
	}
	if !t.removalAccepted {
		path := t.resource()
		var body any
		if t.target.Mode == "docker" {
			path += "?force=true&v=true"
		} else {
			body = object{"apiVersion": "v1", "kind": "DeleteOptions", "propagationPolicy": "Foreground", "preconditions": object{"uid": t.uid}}
		}
		_, err := t.request(ctx, "DELETE", path, body, nil)
		if err != nil && !errors.Is(err, errEngineObjectGone) {
			return err
		}
		t.removalAccepted = true
	}
	if readErr != nil {
		if err := recordTask(work, taskRemoving, t.uid); err != nil {
			return err
		}
	}
	path := t.resource()
	if t.target.Mode == "docker" {
		path += "/json"
	}
	_, err = t.request(ctx, "GET", path, nil, nil)
	if !errors.Is(err, errEngineObjectGone) {
		return errors.Join(ErrProcessUnverified, err)
	}
	if t.target.Mode == "k8s" {
		_, err = t.request(ctx, "GET", t.pods()+"?labelSelector=batch.kubernetes.io%2Fcontroller-uid%3D"+t.uid, nil, confirmEmptyPods)
		if err != nil {
			return errors.Join(ErrProcessUnverified, err)
		}
	}
	return nil
}
