package controller

import (
	"context"
	"sync"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1alpha1 "github.com/k00p/grok-worker-operator/api/v1alpha1"
	"github.com/k00p/grok-worker-operator/internal/metrics"
)

type fakeScraper struct {
	mu      sync.Mutex
	metrics metrics.WorkerMetrics
	err     error
}

func (f *fakeScraper) Scrape(_ context.Context, _ string) (metrics.WorkerMetrics, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.metrics, f.err
}

func (f *fakeScraper) Set(m metrics.WorkerMetrics, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.metrics = m
	f.err = err
}

func newTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatalf("add client-go scheme: %v", err)
	}
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("add v1alpha1 scheme: %v", err)
	}
	return s
}

func baseGrokWorker(name string) *v1alpha1.GrokWorker {
	poll := metav1.Duration{Duration: 10 * time.Second}
	return &v1alpha1.GrokWorker{
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			Namespace:  "workers",
			Generation: 1,
			UID:        types.UID("uid-" + name),
		},
		Spec: v1alpha1.GrokWorkerSpec{
			WorkerName: "worker-" + name,
			Image: v1alpha1.ImageSpec{
				Repository: "ghcr.io/example/grok-worker",
				Tag:        "v1",
			},
			Auth: v1alpha1.AuthSpec{
				APIKeySecretRef: v1alpha1.SecretKeySelector{
					Name: "worker-api-key",
					Key:  "token",
				},
			},
			IdlePollInterval: &poll,
		},
	}
}

func runningWorkerPod(gw *v1alpha1.GrokWorker) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      gw.Name + "-pod-1",
			Namespace: gw.Namespace,
			Labels:    SelectorLabels(gw),
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			PodIP: "10.0.0.42",
			Conditions: []corev1.PodCondition{
				{Type: corev1.PodReady, Status: corev1.ConditionTrue},
			},
		},
	}
}

func TestReconcileCreatesPVCServiceDeployment(t *testing.T) {
	scheme := newTestScheme(t)
	gw := baseGrokWorker("alpha")
	gw.Spec.SpreadAcrossNodes = true

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&v1alpha1.GrokWorker{}).
		WithObjects(gw).
		Build()

	r := &GrokWorkerReconciler{Client: cl, Scheme: scheme, Scraper: &fakeScraper{}}
	res, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: gw.Name, Namespace: gw.Namespace},
	})
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}
	if res.RequeueAfter != 10*time.Second {
		t.Fatalf("expected RequeueAfter 10s, got %v", res.RequeueAfter)
	}

	// Verify PVC (Retain default => no OwnerReference).
	var pvc corev1.PersistentVolumeClaim
	if err := cl.Get(context.Background(), types.NamespacedName{Name: PVCName(gw), Namespace: gw.Namespace}, &pvc); err != nil {
		t.Fatalf("expected PVC to be created: %v", err)
	}
	if len(pvc.OwnerReferences) != 0 {
		t.Fatalf("expected Retain PVC to have no OwnerReferences, got %v", pvc.OwnerReferences)
	}

	// Verify Service.
	var svc corev1.Service
	if err := cl.Get(context.Background(), types.NamespacedName{Name: gw.Name, Namespace: gw.Namespace}, &svc); err != nil {
		t.Fatalf("expected Service to be created: %v", err)
	}
	if len(svc.OwnerReferences) != 1 {
		t.Fatalf("expected Service to have 1 OwnerReference, got %d", len(svc.OwnerReferences))
	}

	// Verify Deployment.
	var deploy appsv1.Deployment
	if err := cl.Get(context.Background(), types.NamespacedName{Name: gw.Name, Namespace: gw.Namespace}, &deploy); err != nil {
		t.Fatalf("expected Deployment to be created: %v", err)
	}
	if deploy.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Fatalf("expected Recreate strategy, got %s", deploy.Spec.Strategy.Type)
	}
	if deploy.Spec.Replicas == nil || *deploy.Spec.Replicas != 1 {
		t.Fatalf("expected 1 replica, got %v", deploy.Spec.Replicas)
	}
	if gotImg := deploymentWorkerImage(&deploy); gotImg != "ghcr.io/example/grok-worker:v1" {
		t.Fatalf("expected image v1, got %s", gotImg)
	}
	if deploy.Spec.Template.Spec.Affinity == nil || deploy.Spec.Template.Spec.Affinity.PodAntiAffinity == nil {
		t.Fatal("expected PodAntiAffinity when spreadAcrossNodes is true")
	}
}

func TestIdleSafeRolloutDefersWhileBusyAndAppliesWhenIdle(t *testing.T) {
	scheme := newTestScheme(t)
	gw := baseGrokWorker("beta")
	gw.Spec.RolloutPolicy = v1alpha1.RolloutPolicyWaitForIdle

	initialDeploy, _, err := BuildDeployment(gw)
	if err != nil {
		t.Fatalf("build initial deployment: %v", err)
	}
	initialDeploy.Status.ReadyReplicas = 1
	pod := runningWorkerPod(gw)

	// Request an image bump to v2.
	gw.Spec.Image.Tag = "v2"
	gw.Generation = 2

	scraper := &fakeScraper{
		metrics: metrics.WorkerMetrics{Connected: true, SessionActive: true},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&v1alpha1.GrokWorker{}).
		WithObjects(gw, initialDeploy, pod).
		Build()

	r := &GrokWorkerReconciler{Client: cl, Scheme: scheme, Scraper: scraper}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: gw.Name, Namespace: gw.Namespace}}

	// First reconcile while session is active: must NOT patch Deployment.
	res, err := r.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile while busy failed: %v", err)
	}
	if res.RequeueAfter != 10*time.Second {
		t.Fatalf("expected requeue 10s, got %v", res.RequeueAfter)
	}

	var deploy appsv1.Deployment
	if err := cl.Get(context.Background(), req.NamespacedName, &deploy); err != nil {
		t.Fatalf("get deployment: %v", err)
	}
	if got := deploymentWorkerImage(&deploy); got != "ghcr.io/example/grok-worker:v1" {
		t.Fatalf("expected deployment to remain on v1 while busy, got %s", got)
	}

	var updatedGW v1alpha1.GrokWorker
	if err := cl.Get(context.Background(), req.NamespacedName, &updatedGW); err != nil {
		t.Fatalf("get gw: %v", err)
	}
	if !updatedGW.Status.PendingUpdate {
		t.Fatal("expected status.pendingUpdate=true while busy")
	}
	if updatedGW.Status.Phase != v1alpha1.PhaseBusy {
		t.Fatalf("expected phase Busy, got %s", updatedGW.Status.Phase)
	}
	if !apimeta.IsStatusConditionTrue(updatedGW.Status.Conditions, v1alpha1.ConditionUpdatePending) {
		t.Fatal("expected UpdatePending condition to be True")
	}

	// Session finishes: flip scraper to idle and reconcile again.
	scraper.Set(metrics.WorkerMetrics{Connected: true, SessionActive: false}, nil)
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile when idle failed: %v", err)
	}

	if err := cl.Get(context.Background(), req.NamespacedName, &deploy); err != nil {
		t.Fatalf("get deployment after idle: %v", err)
	}
	if got := deploymentWorkerImage(&deploy); got != "ghcr.io/example/grok-worker:v2" {
		t.Fatalf("expected deployment to update to v2 once idle, got %s", got)
	}

	if err := cl.Get(context.Background(), req.NamespacedName, &updatedGW); err != nil {
		t.Fatalf("get gw after idle: %v", err)
	}
	if updatedGW.Status.PendingUpdate {
		t.Fatal("expected status.pendingUpdate=false after update applied")
	}
	if apimeta.IsStatusConditionTrue(updatedGW.Status.Conditions, v1alpha1.ConditionUpdatePending) {
		t.Fatal("expected UpdatePending condition to be False after update applied")
	}
}

func TestImmediateRolloutAppliesWhileBusy(t *testing.T) {
	scheme := newTestScheme(t)
	gw := baseGrokWorker("gamma")
	gw.Spec.RolloutPolicy = v1alpha1.RolloutPolicyImmediate

	initialDeploy, _, err := BuildDeployment(gw)
	if err != nil {
		t.Fatalf("build initial deployment: %v", err)
	}
	initialDeploy.Status.ReadyReplicas = 1
	pod := runningWorkerPod(gw)

	gw.Spec.Image.Tag = "v2"
	gw.Generation = 2

	scraper := &fakeScraper{
		metrics: metrics.WorkerMetrics{Connected: true, SessionActive: true},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&v1alpha1.GrokWorker{}).
		WithObjects(gw, initialDeploy, pod).
		Build()

	r := &GrokWorkerReconciler{Client: cl, Scheme: scheme, Scraper: scraper}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: gw.Name, Namespace: gw.Namespace}}

	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	var deploy appsv1.Deployment
	if err := cl.Get(context.Background(), req.NamespacedName, &deploy); err != nil {
		t.Fatalf("get deployment: %v", err)
	}
	if got := deploymentWorkerImage(&deploy); got != "ghcr.io/example/grok-worker:v2" {
		t.Fatalf("expected immediate rollout to apply v2 even when busy, got %s", got)
	}
}

func TestRetentionPolicyDeleteSetsOwnerReference(t *testing.T) {
	scheme := newTestScheme(t)
	gw := baseGrokWorker("delta")
	gw.Spec.Storage.RetentionPolicy = v1alpha1.RetentionPolicyDelete

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&v1alpha1.GrokWorker{}).
		WithObjects(gw).
		Build()

	r := &GrokWorkerReconciler{Client: cl, Scheme: scheme, Scraper: &fakeScraper{}}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: gw.Name, Namespace: gw.Namespace},
	}); err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	var pvc corev1.PersistentVolumeClaim
	if err := cl.Get(context.Background(), types.NamespacedName{Name: PVCName(gw), Namespace: gw.Namespace}, &pvc); err != nil {
		t.Fatalf("get pvc: %v", err)
	}
	if len(pvc.OwnerReferences) != 1 || pvc.OwnerReferences[0].Name != gw.Name {
		t.Fatalf("expected PVC with retentionPolicy=Delete to have OwnerReference to %s, got %+v", gw.Name, pvc.OwnerReferences)
	}
}

func TestCrashLoopBackOffReportsDegradedStatus(t *testing.T) {
	scheme := newTestScheme(t)
	gw := baseGrokWorker("epsilon")

	deploy, _, err := BuildDeployment(gw)
	if err != nil {
		t.Fatalf("build deployment: %v", err)
	}
	crashingPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      gw.Name + "-pod-crash",
			Namespace: gw.Namespace,
			Labels:    SelectorLabels(gw),
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name:         WorkerContainerName,
					Ready:        false,
					RestartCount: 4,
					State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{
							Reason:  "CrashLoopBackOff",
							Message: "back-off 40s restarting failed container",
						},
					},
				},
			},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&v1alpha1.GrokWorker{}).
		WithObjects(gw, deploy, crashingPod).
		Build()

	r := &GrokWorkerReconciler{Client: cl, Scheme: scheme, Scraper: &fakeScraper{}}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: gw.Name, Namespace: gw.Namespace}}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	var updated v1alpha1.GrokWorker
	if err := cl.Get(context.Background(), req.NamespacedName, &updated); err != nil {
		t.Fatalf("get gw: %v", err)
	}
	if updated.Status.Phase != v1alpha1.PhaseDegraded {
		t.Fatalf("expected phase Degraded, got %s", updated.Status.Phase)
	}
	readyCond := apimeta.FindStatusCondition(updated.Status.Conditions, v1alpha1.ConditionReady)
	if readyCond == nil || readyCond.Status != metav1.ConditionFalse || readyCond.Reason != "CrashLoopBackOff" {
		t.Fatalf("expected Ready=False reason CrashLoopBackOff, got %+v", readyCond)
	}
}
