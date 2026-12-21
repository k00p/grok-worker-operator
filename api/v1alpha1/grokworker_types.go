package v1alpha1

import (
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// RolloutPolicy defines how pod template changes are applied to a running worker.
type RolloutPolicy string

const (
	// RolloutPolicyWaitForIdle defers Deployment updates while a worker session is active.
	RolloutPolicyWaitForIdle RolloutPolicy = "WaitForIdle"
	// RolloutPolicyImmediate applies Deployment updates right away regardless of session activity.
	RolloutPolicyImmediate RolloutPolicy = "Immediate"
)

// RetentionPolicy defines what happens to the worker PVC when the GrokWorker CR is deleted.
type RetentionPolicy string

const (
	// RetentionPolicyRetain keeps the PersistentVolumeClaim after the GrokWorker is deleted.
	RetentionPolicyRetain RetentionPolicy = "Retain"
	// RetentionPolicyDelete sets an OwnerReference on the PVC so Kubernetes garbage-collects it.
	RetentionPolicyDelete RetentionPolicy = "Delete"
)

// WorkerPhase summarizes the lifecycle state of a GrokWorker.
type WorkerPhase string

const (
	PhasePending  WorkerPhase = "Pending"
	PhaseIdle     WorkerPhase = "Idle"
	PhaseBusy     WorkerPhase = "Busy"
	PhaseUpdating WorkerPhase = "Updating"
	PhaseDegraded WorkerPhase = "Degraded"
)

// Standard condition types reported in GrokWorkerStatus.Conditions.
const (
	ConditionReady         = "Ready"
	ConditionConnected     = "Connected"
	ConditionSessionActive = "SessionActive"
	ConditionUpdatePending = "UpdatePending"
)

// ImageSpec specifies the worker container image.
type ImageSpec struct {
	// Repository is the container image repository (for example, ghcr.io/example/grok-worker).
	Repository string `json:"repository"`
	// Tag is the image tag. Defaults to "latest".
	// +optional
	Tag string `json:"tag,omitempty"`
	// PullPolicy is the Kubernetes image pull policy. Defaults to IfNotPresent.
	// +optional
	PullPolicy corev1.PullPolicy `json:"pullPolicy,omitempty"`
}

// SecretKeySelector identifies a Secret and key holding a credential.
type SecretKeySelector struct {
	// Name of the Secret in the same namespace as the GrokWorker.
	Name string `json:"name"`
	// Key within the Secret data. Defaults to "token".
	// +optional
	Key string `json:"key,omitempty"`
}

// AuthSpec configures authentication for the self-hosted worker.
type AuthSpec struct {
	// APIKeySecretRef references a Secret containing the personal API key.
	APIKeySecretRef SecretKeySelector `json:"apiKeySecretRef"`
}

// StorageSpec configures persistent workspace storage for the worker.
type StorageSpec struct {
	// Enabled controls whether a PersistentVolumeClaim is provisioned for the worker directory.
	// Defaults to true.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
	// Size is the requested storage capacity. Defaults to "20Gi".
	// +optional
	Size string `json:"size,omitempty"`
	// StorageClassName is the optional StorageClass for the PVC.
	// +optional
	StorageClassName *string `json:"storageClassName,omitempty"`
	// AccessMode is the PVC access mode. Defaults to ReadWriteOnce.
	// +optional
	AccessMode corev1.PersistentVolumeAccessMode `json:"accessMode,omitempty"`
	// RetentionPolicy controls whether the PVC is retained or deleted when the GrokWorker is deleted.
	// Defaults to Retain.
	// +optional
	RetentionPolicy RetentionPolicy `json:"retentionPolicy,omitempty"`
}

// GrokWorkerSpec defines the desired state of a self-hosted Grok Build / Cursor personal worker.
type GrokWorkerSpec struct {
	// WorkerName is the name under which this self-hosted worker registers.
	WorkerName string `json:"workerName"`
	// WorkerDir is the working directory inside the container. Defaults to "/work".
	// +optional
	WorkerDir string `json:"workerDir,omitempty"`
	// Image configures the worker container image.
	Image ImageSpec `json:"image"`
	// ImagePullSecrets lists Secrets for pulling private worker images.
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`
	// Auth configures worker authentication credentials.
	Auth AuthSpec `json:"auth"`
	// Storage configures persistent workspace storage.
	// +optional
	Storage StorageSpec `json:"storage,omitempty"`
	// RolloutPolicy controls whether pod template changes wait for the worker session to become idle.
	// Defaults to WaitForIdle.
	// +optional
	RolloutPolicy RolloutPolicy `json:"rolloutPolicy,omitempty"`
	// MetricsPort is the container port serving /healthz, /readyz, and /metrics. Defaults to 8080.
	// +optional
	MetricsPort int32 `json:"metricsPort,omitempty"`
	// MetricsPath is the HTTP path for Prometheus metrics. Defaults to "/metrics".
	// +optional
	MetricsPath string `json:"metricsPath,omitempty"`
	// IdlePollInterval is how often the operator polls worker metrics. Defaults to "15s".
	// +optional
	IdlePollInterval *metav1.Duration `json:"idlePollInterval,omitempty"`
	// Resources specifies CPU and memory requests/limits for the worker container.
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`
	// Env specifies additional environment variables for the worker container.
	// +optional
	Env []corev1.EnvVar `json:"env,omitempty"`
	// EnvFrom specifies additional environment variable sources for the worker container.
	// +optional
	EnvFrom []corev1.EnvFromSource `json:"envFrom,omitempty"`
	// ExtraVolumes specifies additional volumes mounted into the worker pod.
	// +optional
	ExtraVolumes []corev1.Volume `json:"extraVolumes,omitempty"`
	// ExtraVolumeMounts specifies additional volume mounts for the worker container.
	// +optional
	ExtraVolumeMounts []corev1.VolumeMount `json:"extraVolumeMounts,omitempty"`
	// NodeSelector constrains scheduling to nodes with matching labels.
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// Tolerations allow scheduling onto nodes with matching taints.
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`
	// Affinity specifies custom scheduling affinity rules.
	// +optional
	Affinity *corev1.Affinity `json:"affinity,omitempty"`
	// SpreadAcrossNodes adds preferred pod anti-affinity across worker pods on different nodes.
	// +optional
	SpreadAcrossNodes bool `json:"spreadAcrossNodes,omitempty"`
	// PodAnnotations adds custom annotations to the worker pod template.
	// +optional
	PodAnnotations map[string]string `json:"podAnnotations,omitempty"`
	// PodLabels adds custom labels to the worker pod template.
	// +optional
	PodLabels map[string]string `json:"podLabels,omitempty"`
	// ServiceAccountName specifies the ServiceAccount for the worker pod.
	// +optional
	ServiceAccountName string `json:"serviceAccountName,omitempty"`
	// PodSecurityContext overrides the default pod-level security context.
	// +optional
	PodSecurityContext *corev1.PodSecurityContext `json:"podSecurityContext,omitempty"`
	// SecurityContext overrides the default container-level security context.
	// +optional
	SecurityContext *corev1.SecurityContext `json:"securityContext,omitempty"`
}

// GrokWorkerStatus defines the observed state of a GrokWorker.
type GrokWorkerStatus struct {
	// Phase is the high-level lifecycle phase of the worker.
	// +optional
	Phase WorkerPhase `json:"phase,omitempty"`
	// Connected indicates whether the worker reports cursor_self_hosted_worker_connected > 0.
	// +optional
	Connected bool `json:"connected"`
	// SessionActive indicates whether the worker reports cursor_self_hosted_worker_session_active > 0.
	// +optional
	SessionActive bool `json:"sessionActive"`
	// Ready indicates whether the worker Deployment has a ready replica.
	// +optional
	Ready bool `json:"ready"`
	// CurrentImage is the container image currently applied on the worker Deployment.
	// +optional
	CurrentImage string `json:"currentImage,omitempty"`
	// DesiredImage is the container image requested in spec.image.
	// +optional
	DesiredImage string `json:"desiredImage,omitempty"`
	// PendingUpdate is true when a pod template change is waiting for an active session to go idle.
	// +optional
	PendingUpdate bool `json:"pendingUpdate"`
	// ObservedGeneration is the most recent spec generation reconciled by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// LastTransitionTime records when Phase last changed.
	// +optional
	LastTransitionTime *metav1.Time `json:"lastTransitionTime,omitempty"`
	// Conditions represent the latest available observations of the worker's state.
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// GrokWorker is the Schema for the grokworkers API.
type GrokWorker struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   GrokWorkerSpec   `json:"spec,omitempty"`
	Status GrokWorkerStatus `json:"status,omitempty"`
}

// GrokWorkerList contains a list of GrokWorker.
type GrokWorkerList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []GrokWorker `json:"items"`
}

func init() {
	SchemeBuilder.Register(&GrokWorker{}, &GrokWorkerList{})
}

// DesiredImage returns the fully qualified image reference from spec.image.
func (s *GrokWorkerSpec) DesiredImage() string {
	tag := s.Image.Tag
	if tag == "" {
		tag = "latest"
	}
	return s.Image.Repository + ":" + tag
}

// EffectivePullPolicy returns spec.image.pullPolicy or IfNotPresent.
func (s *GrokWorkerSpec) EffectivePullPolicy() corev1.PullPolicy {
	if s.Image.PullPolicy != "" {
		return s.Image.PullPolicy
	}
	return corev1.PullIfNotPresent
}

// EffectiveWorkerDir returns spec.workerDir or /work.
func (s *GrokWorkerSpec) EffectiveWorkerDir() string {
	if s.WorkerDir != "" {
		return s.WorkerDir
	}
	return "/work"
}

// EffectiveAPIKeySecretKey returns spec.auth.apiKeySecretRef.key or "token".
func (s *GrokWorkerSpec) EffectiveAPIKeySecretKey() string {
	if s.Auth.APIKeySecretRef.Key != "" {
		return s.Auth.APIKeySecretRef.Key
	}
	return "token"
}

// StorageEnabled returns whether persistent storage is enabled (default true).
func (s *GrokWorkerSpec) StorageEnabled() bool {
	if s.Storage.Enabled == nil {
		return true
	}
	return *s.Storage.Enabled
}

// EffectiveStorageSize returns the parsed storage quantity, defaulting to 20Gi.
func (s *GrokWorkerSpec) EffectiveStorageSize() resource.Quantity {
	raw := s.Storage.Size
	if raw == "" {
		raw = "20Gi"
	}
	q, err := resource.ParseQuantity(raw)
	if err != nil {
		return resource.MustParse("20Gi")
	}
	return q
}

// EffectiveAccessMode returns the PVC access mode, defaulting to ReadWriteOnce.
func (s *GrokWorkerSpec) EffectiveAccessMode() corev1.PersistentVolumeAccessMode {
	if s.Storage.AccessMode != "" {
		return s.Storage.AccessMode
	}
	return corev1.ReadWriteOnce
}

// EffectiveRetentionPolicy returns Retain or Delete, defaulting to Retain.
func (s *GrokWorkerSpec) EffectiveRetentionPolicy() RetentionPolicy {
	if s.Storage.RetentionPolicy == RetentionPolicyDelete {
		return RetentionPolicyDelete
	}
	return RetentionPolicyRetain
}

// EffectiveRolloutPolicy returns WaitForIdle or Immediate, defaulting to WaitForIdle.
func (s *GrokWorkerSpec) EffectiveRolloutPolicy() RolloutPolicy {
	if s.RolloutPolicy == RolloutPolicyImmediate {
		return RolloutPolicyImmediate
	}
	return RolloutPolicyWaitForIdle
}

// EffectiveMetricsPort returns spec.metricsPort or 8080.
func (s *GrokWorkerSpec) EffectiveMetricsPort() int32 {
	if s.MetricsPort > 0 {
		return s.MetricsPort
	}
	return 8080
}

// EffectiveMetricsPath returns spec.metricsPath or "/metrics".
func (s *GrokWorkerSpec) EffectiveMetricsPath() string {
	if s.MetricsPath != "" {
		return s.MetricsPath
	}
	return "/metrics"
}

// EffectiveIdlePollInterval returns spec.idlePollInterval or 15s.
func (s *GrokWorkerSpec) EffectiveIdlePollInterval() time.Duration {
	if s.IdlePollInterval != nil && s.IdlePollInterval.Duration > 0 {
		return s.IdlePollInterval.Duration
	}
	return 15 * time.Second
}
