package auth

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Secret names and keys used in-cluster.
const (
	SecretKey            = "auth.json"
	SetupSecretHashKey   = "tokenHash" // hex sha256 of the setup token
	SetupSecretExpiresAt = "expiresAt" // RFC 3339
)

// ErrConflict means the stored state changed since it was loaded.
var ErrConflict = errors.New("the auth state was changed by someone else: reload and retry")

// SecretStore keeps the state in a Kubernetes Secret (in-cluster mode).
// Saves use the resourceVersion of the last load or save, so a concurrent
// writer is detected instead of overwritten.
type SecretStore struct {
	Client    kubernetes.Interface
	Namespace string
	Name      string

	mu              sync.Mutex
	exists          bool
	resourceVersion string
}

func (s *SecretStore) Load(ctx context.Context) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sec, err := s.Client.CoreV1().Secrets(s.Namespace).Get(ctx, s.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		s.exists, s.resourceVersion = false, ""
		return State{Version: stateVersion}, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("reading Secret %s/%s: %w", s.Namespace, s.Name, err)
	}
	s.exists, s.resourceVersion = true, sec.ResourceVersion
	data, ok := sec.Data[SecretKey]
	if !ok || len(data) == 0 {
		return State{Version: stateVersion}, nil
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return State{}, fmt.Errorf("parsing Secret %s/%s: %w", s.Namespace, s.Name, err)
	}
	if st.Version != stateVersion {
		return State{}, fmt.Errorf("Secret %s/%s has version %d, this k8smatic understands %d", s.Namespace, s.Name, st.Version, stateVersion)
	}
	return st, nil
}

func (s *SecretStore) Save(ctx context.Context, st State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st.Version = stateVersion
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: s.Name, Namespace: s.Namespace, ResourceVersion: s.resourceVersion,
			Labels: map[string]string{"app.kubernetes.io/managed-by": "k8smatic"},
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{SecretKey: data},
	}
	var saved *corev1.Secret
	if !s.exists {
		saved, err = s.Client.CoreV1().Secrets(s.Namespace).Create(ctx, sec, metav1.CreateOptions{})
	} else {
		saved, err = s.Client.CoreV1().Secrets(s.Namespace).Update(ctx, sec, metav1.UpdateOptions{})
	}
	switch {
	case apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err):
		return ErrConflict
	case err != nil:
		return fmt.Errorf("saving Secret %s/%s: %w", s.Namespace, s.Name, err)
	}
	s.exists, s.resourceVersion = true, saved.ResourceVersion
	return nil
}

// ReadSetupSecret returns the setup token hash and expiry the installer
// stored, or ok=false when there is none.
func ReadSetupSecret(ctx context.Context, c kubernetes.Interface, namespace, name string) (hash []byte, expires time.Time, ok bool, err error) {
	sec, err := c.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, time.Time{}, false, nil
	}
	if err != nil {
		return nil, time.Time{}, false, err
	}
	hash, err = hex.DecodeString(string(sec.Data[SetupSecretHashKey]))
	if err != nil || len(hash) != 32 {
		return nil, time.Time{}, false, errors.New("setup Secret has no valid token hash")
	}
	expires, err = time.Parse(time.RFC3339, string(sec.Data[SetupSecretExpiresAt]))
	if err != nil {
		return nil, time.Time{}, false, errors.New("setup Secret has no valid expiry")
	}
	return hash, expires, true, nil
}

// SetupSecret builds the Secret holding a new setup token's hash. The token
// itself is only shown to whoever ran the installer.
func SetupSecret(namespace, name, token string, expires time.Time) *corev1.Secret {
	sum := sha256Sum(token)
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: namespace,
			Labels: map[string]string{"app.kubernetes.io/managed-by": "k8smatic"},
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			SetupSecretHashKey:   []byte(hex.EncodeToString(sum[:])),
			SetupSecretExpiresAt: []byte(expires.UTC().Format(time.RFC3339)),
		},
	}
}

// WriterAuditor writes events as JSON lines, e.g. to the pod's stdout.
type WriterAuditor struct {
	W  io.Writer
	mu sync.Mutex
}

func (a *WriterAuditor) Record(e Event) {
	a.mu.Lock()
	defer a.mu.Unlock()
	line, _ := json.Marshal(struct {
		Audit Event `json:"audit"`
	}{e})
	_, _ = a.W.Write(append(line, '\n'))
}
