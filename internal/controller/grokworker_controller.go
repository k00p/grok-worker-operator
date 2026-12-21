package controller

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1alpha1 "github.com/k00p/grok-worker-operator/api/v1alpha1"
	"github.com/k00p/grok-worker-operator/internal/metrics"
)

// GrokWorkerReconciler reconciles a GrokWorker object.
type GrokWorkerReconciler struct {
	client.Client
	Scheme  *runtime.Scheme
	Scraper metrics.Scraper
}

// Reconcile drives the cluster state toward the desired GrokWorker spec with idle-safe rollouts.
func (r *GrokWorkerReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var gw v1alpha1.GrokWorker
	if err := r.Get(ctx, req.NamespacedName, &gw); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// 1. Ensure PersistentVolumeClaim when storage is enabled.
	if gw.Spec.StorageEnabled() {
		if err := r.reconcilePVC(ctx, &gw); err != nil {
			return ctrl.Result{}, err
		}
	}

	// 2. Ensure Service for metrics scraping.
	if err := r.reconcileService(ctx, &gw); err != nil {
		return ctrl.Result{}, err
	}

	// 3. Inspect worker pods and scrape live metrics.
	podInfo, err := r.inspectWorkerPods(ctx, &gw)
	if err != nil {
		return ctrl.Result{}, err
	}

	var workerMetrics metrics.WorkerMetrics
	var scrapeErr error
	if podInfo.hasRunningPod && podInfo.podIP != "" && r.Scraper != nil {
		endpoint := buildMetricsURL(podInfo.podIP, gw.Spec.EffectiveMetricsPort(), gw.Spec.EffectiveMetricsPath())
		workerMetrics, scrapeErr = r.Scraper.Scrape(ctx, endpoint)
		if scrapeErr != nil {
			logger.V(1).Info("failed to scrape worker metrics", "endpoint", endpoint, "error", scrapeErr.Error())
		}
	}

	// 4. Reconcile Deployment with idle-safe rolling updates.
	desiredDeploy, desiredHash, err := BuildDeployment(&gw)
	if err != nil {
		return ctrl.Result{}, err
	}

	var existingDeploy appsv1.Deployment
	deployExists := true
	if err := r.Get(ctx, types.NamespacedName{Name: gw.Name, Namespace: gw.Namespace}, &existingDeploy); err != nil {
		if apierrors.IsNotFound(err) {
			deployExists = false
		} else {
			return ctrl.Result{}, err
		}
	}

	desiredImage := gw.Spec.DesiredImage()
	currentImage := desiredImage
	pendingUpdate := false
	justUpdated := false

	if !deployExists {
		if err := controllerutil.SetControllerReference(&gw, desiredDeploy, r.Scheme); err != nil {
			return ctrl.Result{}, err
		}
		if err := r.Create(ctx, desiredDeploy); err != nil {
			return ctrl.Result{}, err
		}
		existingDeploy = *desiredDeploy
		justUpdated = true
	} else {
		currentImage = deploymentWorkerImage(&existingDeploy)
		currentHash := deploymentTemplateHash(&existingDeploy)

		if currentHash != desiredHash {
			if gw.Spec.EffectiveRolloutPolicy() == v1alpha1.RolloutPolicyWaitForIdle &&
				podInfo.hasRunningPod && workerMetrics.SessionActive {
				// Defer the update until the active session completes.
				pendingUpdate = true
				logger.Info("deferring worker rollout until active session completes",
					"worker", gw.Name, "currentImage", currentImage, "desiredImage", desiredImage)
			} else {
				existingDeploy.Labels = desiredDeploy.Labels
				if existingDeploy.Annotations == nil {
					existingDeploy.Annotations = map[string]string{}
				}
				existingDeploy.Annotations[TemplateHashAnnotation] = desiredHash
				existingDeploy.Spec = desiredDeploy.Spec
				if err := controllerutil.SetControllerReference(&gw, &existingDeploy, r.Scheme); err != nil {
					return ctrl.Result{}, err
				}
				if err := r.Update(ctx, &existingDeploy); err != nil {
					return ctrl.Result{}, err
				}
				currentImage = desiredImage
				justUpdated = true
			}
		}
	}

	// 5. Compute and persist status.
	ready := !justUpdated && existingDeploy.Status.ReadyReplicas >= 1 && podInfo.podReady
	newStatus := computeStatus(&gw, existingDeploy, podInfo, workerMetrics, scrapeErr, currentImage, desiredImage, ready, pendingUpdate, justUpdated)

	if err := r.updateStatusIfChanged(ctx, &gw, newStatus); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: gw.Spec.EffectiveIdlePollInterval()}, nil
}

func (r *GrokWorkerReconciler) reconcilePVC(ctx context.Context, gw *v1alpha1.GrokWorker) error {
	desired := BuildPVC(gw)
	if gw.Spec.EffectiveRetentionPolicy() == v1alpha1.RetentionPolicyDelete {
		if err := controllerutil.SetControllerReference(gw, desired, r.Scheme); err != nil {
			return err
		}
	}

	var existing corev1.PersistentVolumeClaim
	err := r.Get(ctx, types.NamespacedName{Name: desired.Name, Namespace: desired.Namespace}, &existing)
	if apierrors.IsNotFound(err) {
		return r.Create(ctx, desired)
	}
	return err
}

func (r *GrokWorkerReconciler) reconcileService(ctx context.Context, gw *v1alpha1.GrokWorker) error {
	desired := BuildService(gw)
	if err := controllerutil.SetControllerReference(gw, desired, r.Scheme); err != nil {
		return err
	}

	var existing corev1.Service
	err := r.Get(ctx, types.NamespacedName{Name: desired.Name, Namespace: desired.Namespace}, &existing)
	if apierrors.IsNotFound(err) {
		return r.Create(ctx, desired)
	}
	if err != nil {
		return err
	}

	// Keep Service ports and selector in sync while preserving ClusterIP.
	existing.Labels = desired.Labels
	existing.Spec.Selector = desired.Spec.Selector
	existing.Spec.Ports = desired.Spec.Ports
	return r.Update(ctx, &existing)
}

type podInspection struct {
	hasPod         bool
	hasRunningPod  bool
	podReady       bool
	podIP          string
	degraded       bool
	degradedReason string
	degradedMsg    string
}

func (r *GrokWorkerReconciler) inspectWorkerPods(ctx context.Context, gw *v1alpha1.GrokWorker) (podInspection, error) {
	var podList corev1.PodList
	if err := r.List(ctx, &podList,
		client.InNamespace(gw.Namespace),
		client.MatchingLabels(SelectorLabels(gw)),
	); err != nil {
		return podInspection{}, err
	}
	return analyzePods(podList.Items), nil
}

func analyzePods(pods []corev1.Pod) podInspection {
	if len(pods) == 0 {
		return podInspection{}
	}

	// Prefer a non-terminating Running pod; otherwise pick the most recently created pod.
	selected := pods[0]
	for i := range pods {
		p := pods[i]
		if p.DeletionTimestamp == nil && p.Status.Phase == corev1.PodRunning {
			selected = p
			break
		}
		if p.CreationTimestamp.After(selected.CreationTimestamp.Time) {
			selected = p
		}
	}

	info := podInspection{
		hasPod:        true,
		hasRunningPod: selected.DeletionTimestamp == nil && selected.Status.Phase == corev1.PodRunning,
		podIP:         selected.Status.PodIP,
	}

	for _, cond := range selected.Status.Conditions {
		if cond.Type == corev1.PodReady && cond.Status == corev1.ConditionTrue {
			info.podReady = true
			break
		}
	}

	if selected.Status.Phase == corev1.PodFailed {
		info.degraded = true
		info.degradedReason = "PodFailed"
		info.degradedMsg = selected.Status.Message
		if info.degradedMsg == "" {
			info.degradedMsg = "Worker pod entered Failed phase"
		}
		return info
	}

	for _, cs := range selected.Status.ContainerStatuses {
		if cs.State.Waiting != nil && isDegradedWaitingReason(cs.State.Waiting.Reason) {
			info.degraded = true
			info.degradedReason = cs.State.Waiting.Reason
			info.degradedMsg = cs.State.Waiting.Message
			if info.degradedMsg == "" {
				info.degradedMsg = fmt.Sprintf("Container %s is in %s", cs.Name, cs.State.Waiting.Reason)
			}
			return info
		}
		if !cs.Ready && cs.LastTerminationState.Terminated != nil && cs.RestartCount > 0 {
			term := cs.LastTerminationState.Terminated
			if term.Reason == "OOMKilled" || term.ExitCode != 0 {
				info.degraded = true
				info.degradedReason = term.Reason
				if info.degradedReason == "" {
					info.degradedReason = "ContainerRestarting"
				}
				info.degradedMsg = fmt.Sprintf("Container %s exited with code %d (restarts: %d)", cs.Name, term.ExitCode, cs.RestartCount)
				return info
			}
		}
	}

	return info
}

func isDegradedWaitingReason(reason string) bool {
	switch reason {
	case "CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull",
		"CreateContainerConfigError", "CreateContainerError", "InvalidImageName":
		return true
	default:
		return false
	}
}

func computeStatus(
	gw *v1alpha1.GrokWorker,
	deploy appsv1.Deployment,
	podInfo podInspection,
	wm metrics.WorkerMetrics,
	scrapeErr error,
	currentImage, desiredImage string,
	ready, pendingUpdate, justUpdated bool,
) v1alpha1.GrokWorkerStatus {
	status := *gw.Status.DeepCopy()
	status.ObservedGeneration = gw.Generation
	status.CurrentImage = currentImage
	status.DesiredImage = desiredImage
	status.Ready = ready
	status.Connected = wm.Connected
	status.SessionActive = wm.SessionActive
	status.PendingUpdate = pendingUpdate

	// Determine lifecycle phase.
	var phase v1alpha1.WorkerPhase
	switch {
	case podInfo.degraded:
		phase = v1alpha1.PhaseDegraded
	case justUpdated:
		phase = v1alpha1.PhaseUpdating
	case wm.SessionActive && podInfo.hasRunningPod:
		phase = v1alpha1.PhaseBusy
	case ready && wm.Connected:
		phase = v1alpha1.PhaseIdle
	case deploy.Status.ObservedGeneration > 0 && deploy.Status.UpdatedReplicas < 1 && !ready:
		phase = v1alpha1.PhaseUpdating
	default:
		phase = v1alpha1.PhasePending
	}

	now := metav1.Now()
	if status.Phase != phase || status.LastTransitionTime == nil {
		status.Phase = phase
		status.LastTransitionTime = &now
	}

	// Ready condition.
	if ready {
		apimeta.SetStatusCondition(&status.Conditions, metav1.Condition{
			Type:               v1alpha1.ConditionReady,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: gw.Generation,
			Reason:             "WorkerReady",
			Message:            "Worker deployment has a ready replica",
		})
	} else if podInfo.degraded {
		apimeta.SetStatusCondition(&status.Conditions, metav1.Condition{
			Type:               v1alpha1.ConditionReady,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: gw.Generation,
			Reason:             podInfo.degradedReason,
			Message:            podInfo.degradedMsg,
		})
	} else {
		apimeta.SetStatusCondition(&status.Conditions, metav1.Condition{
			Type:               v1alpha1.ConditionReady,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: gw.Generation,
			Reason:             "WorkerNotReady",
			Message:            "Waiting for worker pod to become ready",
		})
	}

	// Connected condition.
	if wm.Connected {
		apimeta.SetStatusCondition(&status.Conditions, metav1.Condition{
			Type:               v1alpha1.ConditionConnected,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: gw.Generation,
			Reason:             "Connected",
			Message:            "Worker is connected to the control plane",
		})
	} else {
		msg := "Worker is not reporting as connected"
		reason := "Disconnected"
		if scrapeErr != nil {
			reason = "MetricsUnavailable"
			msg = fmt.Sprintf("Failed to scrape worker metrics: %v", scrapeErr)
		}
		apimeta.SetStatusCondition(&status.Conditions, metav1.Condition{
			Type:               v1alpha1.ConditionConnected,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: gw.Generation,
			Reason:             reason,
			Message:            msg,
		})
	}

	// SessionActive condition.
	if wm.SessionActive {
		apimeta.SetStatusCondition(&status.Conditions, metav1.Condition{
			Type:               v1alpha1.ConditionSessionActive,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: gw.Generation,
			Reason:             "SessionInProgress",
			Message:            "Worker is currently executing an active session",
		})
	} else {
		apimeta.SetStatusCondition(&status.Conditions, metav1.Condition{
			Type:               v1alpha1.ConditionSessionActive,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: gw.Generation,
			Reason:             "Idle",
			Message:            "No active session on worker",
		})
	}

	// UpdatePending condition.
	if pendingUpdate {
		apimeta.SetStatusCondition(&status.Conditions, metav1.Condition{
			Type:               v1alpha1.ConditionUpdatePending,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: gw.Generation,
			Reason:             "WaitingForIdle",
			Message:            fmt.Sprintf("Deferring rollout to %s until active session finishes", desiredImage),
		})
	} else {
		apimeta.SetStatusCondition(&status.Conditions, metav1.Condition{
			Type:               v1alpha1.ConditionUpdatePending,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: gw.Generation,
			Reason:             "UpToDate",
			Message:            "Deployment matches desired pod template",
		})
	}

	return status
}

func (r *GrokWorkerReconciler) updateStatusIfChanged(ctx context.Context, gw *v1alpha1.GrokWorker, next v1alpha1.GrokWorkerStatus) error {
	gw.Status = next
	return r.Status().Update(ctx, gw)
}

func deploymentTemplateHash(d *appsv1.Deployment) string {
	if d.Annotations != nil {
		if h := d.Annotations[TemplateHashAnnotation]; h != "" {
			return h
		}
	}
	if d.Spec.Template.Annotations != nil {
		return d.Spec.Template.Annotations[TemplateHashAnnotation]
	}
	return ""
}

func deploymentWorkerImage(d *appsv1.Deployment) string {
	for _, c := range d.Spec.Template.Spec.Containers {
		if c.Name == WorkerContainerName {
			return c.Image
		}
	}
	if len(d.Spec.Template.Spec.Containers) > 0 {
		return d.Spec.Template.Spec.Containers[0].Image
	}
	return ""
}

func buildMetricsURL(ip string, port int32, path string) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return "http://" + net.JoinHostPort(ip, strconv.Itoa(int(port))) + path
}

// SetupWithManager sets up the controller with the Manager.
func (r *GrokWorkerReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1alpha1.GrokWorker{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Watches(
			&corev1.Pod{},
			handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
				labels := obj.GetLabels()
				if labels == nil {
					return nil
				}
				workerName := labels[LabelWorkerName]
				if workerName == "" {
					return nil
				}
				return []reconcile.Request{
					{NamespacedName: types.NamespacedName{Name: workerName, Namespace: obj.GetNamespace()}},
				}
			}),
		).
		Complete(r)
}
