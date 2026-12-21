package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	v1alpha1 "github.com/k00p/grok-worker-operator/api/v1alpha1"
)

const (
	LabelAppName      = "app.kubernetes.io/name"
	LabelAppInstance  = "app.kubernetes.io/instance"
	LabelAppManagedBy = "app.kubernetes.io/managed-by"
	LabelWorkerName   = "grokworker.io/worker"

	AppNameValue   = "grok-worker"
	ManagedByValue = "grok-worker-operator"

	TemplateHashAnnotation    = "grokworker.io/template-hash"
	RetentionPolicyAnnotation = "grokworker.io/retention-policy"

	WorkerContainerName = "worker"
	ManagementPortName  = "management"
)

// SelectorLabels returns the immutable pod selector labels for a GrokWorker.
func SelectorLabels(gw *v1alpha1.GrokWorker) map[string]string {
	return map[string]string{
		LabelAppName:      AppNameValue,
		LabelAppInstance:  gw.Name,
		LabelAppManagedBy: ManagedByValue,
		LabelWorkerName:   gw.Name,
	}
}

// PVCName returns the PersistentVolumeClaim name for a GrokWorker.
func PVCName(gw *v1alpha1.GrokWorker) string {
	return gw.Name + "-work"
}

// BuildPVC constructs the desired PersistentVolumeClaim for a GrokWorker.
func BuildPVC(gw *v1alpha1.GrokWorker) *corev1.PersistentVolumeClaim {
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      PVCName(gw),
			Namespace: gw.Namespace,
			Labels:    SelectorLabels(gw),
			Annotations: map[string]string{
				RetentionPolicyAnnotation: string(gw.Spec.EffectiveRetentionPolicy()),
			},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{
				gw.Spec.EffectiveAccessMode(),
			},
			StorageClassName: gw.Spec.Storage.StorageClassName,
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: gw.Spec.EffectiveStorageSize(),
				},
			},
		},
	}
	return pvc
}

// BuildService constructs the ClusterIP Service exposing the worker management/metrics port.
func BuildService(gw *v1alpha1.GrokWorker) *corev1.Service {
	port := gw.Spec.EffectiveMetricsPort()
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      gw.Name,
			Namespace: gw.Namespace,
			Labels:    SelectorLabels(gw),
		},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: SelectorLabels(gw),
			Ports: []corev1.ServicePort{
				{
					Name:       ManagementPortName,
					Protocol:   corev1.ProtocolTCP,
					Port:       port,
					TargetPort: intstr.FromString(ManagementPortName),
				},
			},
		},
	}
}

// BuildPodTemplateSpec constructs the desired PodTemplateSpec without the template hash annotation.
func BuildPodTemplateSpec(gw *v1alpha1.GrokWorker) corev1.PodTemplateSpec {
	port := gw.Spec.EffectiveMetricsPort()
	workerDir := gw.Spec.EffectiveWorkerDir()

	podLabels := make(map[string]string, len(gw.Spec.PodLabels)+4)
	for k, v := range gw.Spec.PodLabels {
		podLabels[k] = v
	}
	for k, v := range SelectorLabels(gw) {
		podLabels[k] = v
	}

	var podAnnotations map[string]string
	if len(gw.Spec.PodAnnotations) > 0 {
		podAnnotations = make(map[string]string, len(gw.Spec.PodAnnotations))
		for k, v := range gw.Spec.PodAnnotations {
			if k == TemplateHashAnnotation {
				continue
			}
			podAnnotations[k] = v
		}
	}

	env := []corev1.EnvVar{
		{Name: "WORKER_NAME", Value: gw.Spec.WorkerName},
		{Name: "WORKER_DIR", Value: workerDir},
		{Name: "MANAGEMENT_ADDR", Value: fmt.Sprintf("0.0.0.0:%d", port)},
		{Name: "CURSOR_API_KEY_FILE", Value: "/var/run/grok-worker/cursor-api-key"},
	}
	env = append(env, gw.Spec.Env...)

	volumeMounts := []corev1.VolumeMount{
		{Name: "work", MountPath: workerDir},
		{Name: "credentials", MountPath: "/var/run/grok-worker", ReadOnly: true},
		{Name: "tmp", MountPath: "/tmp"},
	}
	volumeMounts = append(volumeMounts, gw.Spec.ExtraVolumeMounts...)

	workVolume := corev1.Volume{Name: "work"}
	if gw.Spec.StorageEnabled() {
		workVolume.VolumeSource = corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: PVCName(gw),
			},
		}
	} else {
		workVolume.VolumeSource = corev1.VolumeSource{
			EmptyDir: &corev1.EmptyDirVolumeSource{},
		}
	}

	secretMode := int32(0440)
	volumes := []corev1.Volume{
		workVolume,
		{
			Name: "credentials",
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName:  gw.Spec.Auth.APIKeySecretRef.Name,
					DefaultMode: &secretMode,
					Items: []corev1.KeyToPath{
						{
							Key:  gw.Spec.EffectiveAPIKeySecretKey(),
							Path: "cursor-api-key",
						},
					},
				},
			},
		},
		{
			Name: "tmp",
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		},
	}
	volumes = append(volumes, gw.Spec.ExtraVolumes...)

	podSecCtx := gw.Spec.PodSecurityContext
	if podSecCtx == nil {
		runAsNonRoot := true
		uid := int64(1000)
		podSecCtx = &corev1.PodSecurityContext{
			RunAsNonRoot: &runAsNonRoot,
			RunAsUser:    &uid,
			RunAsGroup:   &uid,
			FSGroup:      &uid,
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		}
	}

	containerSecCtx := gw.Spec.SecurityContext
	if containerSecCtx == nil {
		allowPrivEsc := false
		containerSecCtx = &corev1.SecurityContext{
			AllowPrivilegeEscalation: &allowPrivEsc,
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
		}
	}

	affinity := buildAffinity(gw.Spec.Affinity, gw.Spec.SpreadAcrossNodes)
	termGrace := int64(60)

	return corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{
			Labels:      podLabels,
			Annotations: podAnnotations,
		},
		Spec: corev1.PodSpec{
			ServiceAccountName:            gw.Spec.ServiceAccountName,
			ImagePullSecrets:              gw.Spec.ImagePullSecrets,
			SecurityContext:               podSecCtx,
			TerminationGracePeriodSeconds: &termGrace,
			NodeSelector:                  gw.Spec.NodeSelector,
			Tolerations:                   gw.Spec.Tolerations,
			Affinity:                      affinity,
			Containers: []corev1.Container{
				{
					Name:            WorkerContainerName,
					Image:           gw.Spec.DesiredImage(),
					ImagePullPolicy: gw.Spec.EffectivePullPolicy(),
					Env:             env,
					EnvFrom:         gw.Spec.EnvFrom,
					Ports: []corev1.ContainerPort{
						{
							Name:          ManagementPortName,
							ContainerPort: port,
							Protocol:      corev1.ProtocolTCP,
						},
					},
					StartupProbe: &corev1.Probe{
						ProbeHandler: corev1.ProbeHandler{
							HTTPGet: &corev1.HTTPGetAction{
								Path: "/healthz",
								Port: intstr.FromString(ManagementPortName),
							},
						},
						PeriodSeconds:    5,
						FailureThreshold: 36,
					},
					LivenessProbe: &corev1.Probe{
						ProbeHandler: corev1.ProbeHandler{
							HTTPGet: &corev1.HTTPGetAction{
								Path: "/healthz",
								Port: intstr.FromString(ManagementPortName),
							},
						},
						PeriodSeconds:    20,
						FailureThreshold: 3,
					},
					ReadinessProbe: &corev1.Probe{
						ProbeHandler: corev1.ProbeHandler{
							HTTPGet: &corev1.HTTPGetAction{
								Path: "/readyz",
								Port: intstr.FromString(ManagementPortName),
							},
						},
						PeriodSeconds:    10,
						FailureThreshold: 3,
					},
					SecurityContext: containerSecCtx,
					Resources:       gw.Spec.Resources,
					VolumeMounts:    volumeMounts,
				},
			},
			Volumes: volumes,
		},
	}
}

func buildAffinity(base *corev1.Affinity, spreadAcrossNodes bool) *corev1.Affinity {
	if !spreadAcrossNodes {
		return base.DeepCopy()
	}
	var aff *corev1.Affinity
	if base != nil {
		aff = base.DeepCopy()
	} else {
		aff = &corev1.Affinity{}
	}
	if aff.PodAntiAffinity == nil {
		aff.PodAntiAffinity = &corev1.PodAntiAffinity{}
	}
	aff.PodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution = append(
		aff.PodAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution,
		corev1.WeightedPodAffinityTerm{
			Weight: 100,
			PodAffinityTerm: corev1.PodAffinityTerm{
				TopologyKey: "kubernetes.io/hostname",
				LabelSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{
						LabelAppManagedBy: ManagedByValue,
					},
				},
			},
		},
	)
	return aff
}

// TemplateHash computes a deterministic SHA-256 hex digest of a PodTemplateSpec.
func TemplateHash(tmpl corev1.PodTemplateSpec) (string, error) {
	raw, err := json.Marshal(tmpl)
	if err != nil {
		return "", fmt.Errorf("marshal pod template for hash: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8]), nil
}

// BuildDeployment constructs the desired 1-replica Recreate Deployment and returns it with its template hash.
func BuildDeployment(gw *v1alpha1.GrokWorker) (*appsv1.Deployment, string, error) {
	tmpl := BuildPodTemplateSpec(gw)
	hash, err := TemplateHash(tmpl)
	if err != nil {
		return nil, "", err
	}

	if tmpl.Annotations == nil {
		tmpl.Annotations = map[string]string{}
	}
	tmpl.Annotations[TemplateHashAnnotation] = hash

	replicas := int32(1)
	deploy := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      gw.Name,
			Namespace: gw.Namespace,
			Labels:    SelectorLabels(gw),
			Annotations: map[string]string{
				TemplateHashAnnotation: hash,
			},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Strategy: appsv1.DeploymentStrategy{
				Type: appsv1.RecreateDeploymentStrategyType,
			},
			Selector: &metav1.LabelSelector{
				MatchLabels: SelectorLabels(gw),
			},
			Template: tmpl,
		},
	}
	return deploy, hash, nil
}
