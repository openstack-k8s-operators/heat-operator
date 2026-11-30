/*

"Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package heat

import (
	"fmt"

	heatv1beta1 "github.com/openstack-k8s-operators/heat-operator/api/v1beta1"

	"github.com/openstack-k8s-operators/lib-common/modules/common/pod"
	"github.com/openstack-k8s-operators/lib-common/modules/common/volume"
	"github.com/openstack-k8s-operators/lib-common/modules/users"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

const (
	// DBSyncCommand re-applies the Heat database schema
	DBSyncCommand = "/usr/bin/heat-manage --config-dir /etc/heat/heat.conf.d db_sync"
	// RotateAuthEncryptionKeyCommand re-encrypts data with the current auth encryption key
	RotateAuthEncryptionKeyCommand = "/usr/bin/heat-manage --config-dir /etc/heat/heat.conf.d rotate_auth_encryption_key"
)

// DBSyncJob function
func DBSyncJob(
	instance *heatv1beta1.Heat,
	labels map[string]string,
) *batchv1.Job {
	return manageJob(instance, labels, ServiceName+"-db-sync", DBSyncCommand)
}

// AuthEncryptionKeyRotationJob re-encrypts Heat database data with the current
// auth encryption key. The key hash in the name keeps a new rotation from
// reusing a previous, already completed Job.
func AuthEncryptionKeyRotationJob(
	instance *heatv1beta1.Heat,
	labels map[string]string,
	keyHash string,
) *batchv1.Job {
	shortHash := keyHash
	if len(shortHash) > 12 {
		shortHash = shortHash[:12]
	}
	name := fmt.Sprintf("%s-auth-encryption-key-rotation-%s", ServiceName, shortHash)
	return manageJob(instance, labels, name, RotateAuthEncryptionKeyCommand)
}

func manageJob(
	instance *heatv1beta1.Heat,
	labels map[string]string,
	name string,
	command string,
) *batchv1.Job {
	args := []string{"-c", command}

	volumes := GetVolumes(ServiceName, instance.Name,
		instance.Spec.ExtraMounts, DbsyncPropagation)
	volumeMounts := getDBSyncVolumeMounts(instance.Spec.ExtraMounts, DbsyncPropagation)
	secretVolumes, secretMounts := volume.ConfigSecretVolumes(instance.Spec.CustomServiceConfigSecrets)
	volumes = append(volumes, secretVolumes...)
	volumeMounts = append(volumeMounts, secretMounts...)

	// add CA cert if defined
	if instance.Spec.HeatAPI.TLS.CaBundleSecretName != "" {
		volumes = append(volumes, instance.Spec.HeatAPI.TLS.CreateVolume())
		volumeMounts = append(volumeMounts, instance.Spec.HeatAPI.TLS.CreateVolumeMounts(nil)...)
	}

	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: instance.Namespace,
			Labels:    labels,
		},
		Spec: batchv1.JobSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyOnFailure,
					ServiceAccountName:           instance.RbacResourceName(),
					AutomountServiceAccountToken: ptr.To(false),
					SecurityContext:              pod.RestrictivePodSecurityContext(users.HeatUID, users.HeatGID),
					Containers: []corev1.Container{
						{
							Name: name,
							Command: []string{
								"/bin/bash",
							},
							Args:            args,
							Image:           instance.Spec.HeatEngine.ContainerImage,
							SecurityContext: pod.RestrictiveSecurityContext(users.HeatUID, users.HeatGID),
							Env:             []corev1.EnvVar{},
							VolumeMounts:    volumeMounts,
						},
					},
					Volumes: volumes,
				},
			},
		},
	}

	if instance.Spec.NodeSelector != nil {
		job.Spec.Template.Spec.NodeSelector = *instance.Spec.NodeSelector
	}

	return job
}
