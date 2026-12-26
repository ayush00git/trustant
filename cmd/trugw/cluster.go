// Copyright 2025-2026 Nuvolaris Inc
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published
// by the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package main

// cluster.go talks to OpenServerless (its provisioning API) and to the
// Kubernetes API: one user, then one Secret, volume, Deployment and Service
// per account, in the namespace of the user pods.

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// Cluster is what the gateway needs; tests use a fake.
type Cluster interface {
	UserExists(ctx context.Context, name string) (bool, error)
	// CreateUser makes the OpenServerless user and waits until it is ready;
	// errNameTaken when the name is used or retained.
	CreateUser(ctx context.Context, name, email, password string) error
	DeleteUser(ctx context.Context, name string) error
	CreatePod(ctx context.Context, a Account, opsPassword string) error // stopped
	DeletePod(ctx context.Context, name string) error
	Scale(ctx context.Context, name string, replicas int) error
	Ready(ctx context.Context, name string) (bool, error)
	Running(ctx context.Context) ([]string, error)
	PodURL(name string) string
}

const serviceAccountDir = "/var/run/secrets/kubernetes.io/serviceaccount"

type kubeCluster struct {
	cfg    Config
	api    string
	token  func() (string, error)
	client *http.Client
}

func newKubeCluster(cfg Config) (*kubeCluster, error) {
	ca, err := os.ReadFile(serviceAccountDir + "/ca.crt")
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("invalid Kubernetes CA")
	}
	return &kubeCluster{cfg: cfg,
		api: "https://" + net.JoinHostPort(os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")),
		token: func() (string, error) { // rotated by the kubelet
			b, err := os.ReadFile(serviceAccountDir + "/token")
			return strings.TrimSpace(string(b)), err
		},
		client: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}},
	}, nil
}

type kubeError struct {
	Status  int
	Message string
}

func (e *kubeError) Error() string { return fmt.Sprintf("kubernetes: %d %s", e.Status, e.Message) }

func kubeStatus(err error) int {
	var k *kubeError
	if errors.As(err, &k) {
		return k.Status
	}
	return 0
}

func (k *kubeCluster) do(ctx context.Context, method, path, contentType string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, k.api+path, reader)
	if err != nil {
		return err
	}
	token, err := k.token()
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if contentType == "" {
		contentType = "application/json"
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := k.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var st struct{ Message string }
		json.Unmarshal(data, &st)
		return &kubeError{resp.StatusCode, st.Message}
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ---------------------------------------------------------------------------
// OpenServerless users
// ---------------------------------------------------------------------------

func (k *kubeCluster) userPath(name string) string {
	return "/apis/openserverless.org/v1/namespaces/" + k.cfg.OpsNamespace + "/whisksusers/" + name
}

func (k *kubeCluster) UserExists(ctx context.Context, name string) (bool, error) {
	err := k.do(ctx, http.MethodGet, k.userPath(name), "", nil, nil)
	if kubeStatus(err) == http.StatusNotFound {
		return false, nil
	}
	return err == nil, err
}

func (k *kubeCluster) CreateUser(ctx context.Context, name, email, password string) error {
	body, _ := json.Marshal(map[string]string{"user": name, "email": email, "password": password, "services": "all"})
	for {
		status, message, err := k.provision(ctx, body)
		if err != nil {
			return err
		}
		if status == http.StatusAccepted {
			break
		}
		switch {
		case status == http.StatusConflict, status == http.StatusBadRequest && strings.Contains(strings.ToLower(message), "reserved"):
			return errNameTaken
		case status == http.StatusServiceUnavailable && !strings.Contains(message, "User created"):
			// The API reads its token at the first request: try again.
			if err := sleep(ctx, 2*time.Second); err != nil {
				return fmt.Errorf("provisioning API: %s", message)
			}
		default:
			return fmt.Errorf("provisioning API: %d %s", status, message)
		}
	}
	for {
		var user struct {
			Status struct {
				Conditions []struct{ Type, Status string }
			}
		}
		if err := k.do(ctx, http.MethodGet, k.userPath(name), "", nil, &user); err != nil && kubeStatus(err) != http.StatusNotFound {
			return err
		}
		for _, c := range user.Status.Conditions {
			if c.Type == "Ready" && c.Status == "True" {
				return nil
			}
		}
		if err := sleep(ctx, 2*time.Second); err != nil {
			return fmt.Errorf("user %s is not ready: %w", name, err)
		}
	}
}

func (k *kubeCluster) provision(ctx context.Context, body []byte) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, k.cfg.TraefikURL+"/system/api/v1/users", bytes.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	req.Host = k.cfg.OpsDomain
	req.Header.Set("Authorization", "Bearer "+k.cfg.ProvisioningToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	var answer struct{ Message string }
	json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&answer)
	return resp.StatusCode, answer.Message, nil
}

// DeleteUser deletes the user and waits: the operator removes its data,
// routes and published page before the object disappears.
func (k *kubeCluster) DeleteUser(ctx context.Context, name string) error {
	return k.deleteAndWait(ctx, k.userPath(name))
}

func (k *kubeCluster) deleteAndWait(ctx context.Context, path string) error {
	if err := k.do(ctx, http.MethodDelete, path, "", nil, nil); err != nil {
		if kubeStatus(err) == http.StatusNotFound {
			return nil
		}
		return err
	}
	for {
		err := k.do(ctx, http.MethodGet, path, "", nil, nil)
		if kubeStatus(err) == http.StatusNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		if err := sleep(ctx, 2*time.Second); err != nil {
			return fmt.Errorf("%s is still there: %w", path, err)
		}
	}
}

// ---------------------------------------------------------------------------
// User pods
// ---------------------------------------------------------------------------

type obj = map[string]any

const userLabel = "trustant.ai/user"

func podName(name string) string { return "u-" + name }

func (k *kubeCluster) PodURL(name string) string {
	return "http://" + podName(name) + "." + k.cfg.PodNamespace + ".svc:8910"
}

func (k *kubeCluster) collection(kind string) string {
	group := "/api/v1"
	if kind == "deployments" {
		group = "/apis/apps/v1"
	}
	return group + "/namespaces/" + k.cfg.PodNamespace + "/" + kind
}

func (k *kubeCluster) manifests(a Account, opsPassword, traefikIP string) []struct {
	kind string
	body obj
} {
	labels := obj{"app": "trustant-user", userLabel: a.Name}
	meta := obj{"name": podName(a.Name), "labels": labels}
	d := k.cfg.OpsDomain
	type item = struct {
		kind string
		body obj
	}
	return []item{
		{"secrets", obj{"apiVersion": "v1", "kind": "Secret", "metadata": meta, "stringData": obj{
			"TRUSTANT_HOSTED": "1", "TRUSTANT_HOSTED_APP": a.Name, "TRUSTANT_HOSTED_PASSWORD": opsPassword,
			"TRUSTANT_HOSTED_TOKEN": a.PodToken, "TRUSTANT_PUBLIC_URL": k.cfg.appURL(a.Name),
			"TRUSTANT_REMOVAL": a.Removal.UTC().Format(time.RFC3339), "OPS_APIHOST": "http://" + d}}},
		{"persistentvolumeclaims", obj{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": meta, "spec": obj{
			"accessModes": []string{"ReadWriteOnce"}, "resources": obj{"requests": obj{"storage": "2Gi"}}}}},
		{"services", obj{"apiVersion": "v1", "kind": "Service", "metadata": meta, "spec": obj{
			"selector": labels, "ports": []obj{{"port": 8910}}}}},
		{"deployments", obj{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": meta, "spec": obj{
			"replicas": 0, "strategy": obj{"type": "Recreate"}, "revisionHistoryLimit": 1,
			"selector": obj{"matchLabels": labels},
			"template": obj{"metadata": obj{"labels": labels}, "spec": obj{
				"automountServiceAccountToken": false, "enableServiceLinks": false, "terminationGracePeriodSeconds": 5,
				// miniops.me resolves to 127.0.0.1: send it to Traefik.
				"hostAliases": []obj{{"ip": traefikIP, "hostnames": []string{d, a.Name + "." + d, "s3." + d, "stream." + d}}},
				// The Redis URL has the bare service name.
				"dnsConfig": obj{"searches": []string{k.cfg.OpsNamespace + ".svc.cluster.local"}},
				"securityContext": obj{"runAsNonRoot": true, "runAsUser": 769, "runAsGroup": 769, "fsGroup": 769,
					"seccompProfile": obj{"type": "RuntimeDefault"}},
				"containers": []obj{{
					"name": "trustant", "image": k.cfg.UserImage, "imagePullPolicy": "IfNotPresent",
					"command":    []string{"tini", "--", "bash", "-c", `export PATH="$HOME/.local/bin:$(ls -d $HOME/.ops/linux-*/bin | head -1):$PATH"; exec /usr/local/bin/trustant`},
					"workingDir": "/home/trustant", "env": []obj{{"name": "HOME", "value": "/home/trustant"}},
					"envFrom":         []obj{{"secretRef": obj{"name": podName(a.Name)}}},
					"ports":           []obj{{"containerPort": 8910}},
					"readinessProbe":  obj{"httpGet": obj{"path": "/healthz", "port": 8910}, "periodSeconds": 1, "failureThreshold": 5},
					"securityContext": obj{"allowPrivilegeEscalation": false, "capabilities": obj{"drop": []string{"ALL"}}},
					"resources": obj{"requests": obj{"cpu": "50m", "memory": "256Mi"},
						"limits": obj{"cpu": k.cfg.PodCPU, "memory": k.cfg.PodMemory, "ephemeral-storage": "4Gi"}},
					"volumeMounts": []obj{
						{"name": "data", "mountPath": "/home/trustant/workspace", "subPath": "workspace"},
						{"name": "data", "mountPath": "/home/trustant/workbench", "subPath": "workbench"}},
				}},
				"volumes": []obj{{"name": "data", "persistentVolumeClaim": obj{"claimName": podName(a.Name)}}},
			}}}}},
	}
}

func (k *kubeCluster) CreatePod(ctx context.Context, a Account, opsPassword string) error {
	host := strings.TrimPrefix(strings.TrimPrefix(k.cfg.TraefikURL, "http://"), "https://")
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
	if err != nil || len(ips) == 0 {
		return fmt.Errorf("cannot resolve %s: %v", host, err)
	}
	for _, m := range k.manifests(a, opsPassword, ips[0].String()) {
		if err := k.do(ctx, http.MethodPost, k.collection(m.kind), "", m.body, nil); err != nil {
			return fmt.Errorf("creating %s: %w", m.kind, err)
		}
	}
	return nil
}

func (k *kubeCluster) DeletePod(ctx context.Context, name string) error {
	for _, kind := range []string{"deployments", "services", "secrets", "persistentvolumeclaims"} {
		path := k.collection(kind) + "/" + podName(name)
		var err error
		if kind == "persistentvolumeclaims" {
			err = k.deleteAndWait(ctx, path) // held until the pod is gone
		} else {
			body := obj{"propagationPolicy": "Background"}
			if err = k.do(ctx, http.MethodDelete, path, "", body, nil); kubeStatus(err) == http.StatusNotFound {
				err = nil
			}
		}
		if err != nil {
			return fmt.Errorf("deleting %s: %w", kind, err)
		}
	}
	return nil
}

func (k *kubeCluster) Scale(ctx context.Context, name string, replicas int) error {
	return k.do(ctx, http.MethodPatch, k.collection("deployments")+"/"+podName(name), "application/merge-patch+json",
		obj{"spec": obj{"replicas": replicas}}, nil)
}

type deployment struct {
	Metadata struct {
		Labels     map[string]string
		Generation int64
	}
	Spec   struct{ Replicas int }
	Status struct {
		ReadyReplicas      int
		ObservedGeneration int64
	}
}

func (k *kubeCluster) Ready(ctx context.Context, name string) (bool, error) {
	var d deployment
	err := k.do(ctx, http.MethodGet, k.collection("deployments")+"/"+podName(name), "", nil, &d)
	if err != nil || d.Spec.Replicas == 0 || d.Status.ReadyReplicas == 0 || d.Status.ObservedGeneration < d.Metadata.Generation {
		return false, err
	}
	return answers(ctx, k.PodURL(name)), nil
}

// answers tells whether a pod can be reached from here. Kubernetes calls it
// ready some seconds before the network policy and the Service let us in.
func answers(ctx context.Context, url string) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/healthz", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode < 300
}

func (k *kubeCluster) Running(ctx context.Context) ([]string, error) {
	var list struct{ Items []deployment }
	if err := k.do(ctx, http.MethodGet, k.collection("deployments"), "", nil, &list); err != nil {
		return nil, err
	}
	var names []string
	for _, d := range list.Items {
		if user := d.Metadata.Labels[userLabel]; user != "" && d.Spec.Replicas > 0 {
			names = append(names, user)
		}
	}
	return names, nil
}
