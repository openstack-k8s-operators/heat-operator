/*
Copyright 2022.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package functional_test

import (
	"fmt"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2" //revive:disable:dot-imports
	. "github.com/onsi/gomega"    //revive:disable:dot-imports
	"gopkg.in/ini.v1"

	//revive:disable-next-line:dot-imports
	. "github.com/openstack-k8s-operators/lib-common/modules/common/test/helpers"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	mariadb_test "github.com/openstack-k8s-operators/mariadb-operator/api/test/helpers"

	heatv1 "github.com/openstack-k8s-operators/heat-operator/api/v1beta1"
	"github.com/openstack-k8s-operators/heat-operator/internal/heat"
	memcachedv1 "github.com/openstack-k8s-operators/infra-operator/apis/memcached/v1beta1"
	rabbitmqv1 "github.com/openstack-k8s-operators/infra-operator/apis/rabbitmq/v1beta1"
	keystonev1 "github.com/openstack-k8s-operators/keystone-operator/api/v1beta1"
	condition "github.com/openstack-k8s-operators/lib-common/modules/common/condition"
	"github.com/openstack-k8s-operators/lib-common/modules/common/service"
	mariadbv1 "github.com/openstack-k8s-operators/mariadb-operator/api/v1beta1"
)

var _ = Describe("Heat controller", func() {

	var heatName types.NamespacedName
	var heatTransportURLName types.NamespacedName
	var heatConfigSecretName types.NamespacedName
	var memcachedName types.NamespacedName
	var memcachedSpec memcachedv1.MemcachedSpec
	var keystoneAPI *keystonev1.KeystoneAPI
	var heatDbSyncName types.NamespacedName
	var heatDbPurgeCronJobName types.NamespacedName

	BeforeEach(func() {

		heatName = types.NamespacedName{
			Name:      "heat",
			Namespace: namespace,
		}
		heatTransportURLName = types.NamespacedName{
			Namespace: namespace,
			Name:      heatName.Name + "-heat-transport",
		}
		heatConfigSecretName = types.NamespacedName{
			Namespace: namespace,
			Name:      heatName.Name + "-config-data",
		}
		memcachedName = types.NamespacedName{
			Name:      "memcached",
			Namespace: namespace,
		}
		memcachedSpec = memcachedv1.MemcachedSpec{
			MemcachedSpecCore: memcachedv1.MemcachedSpecCore{
				Replicas: ptr.To[int32](3),
			},
		}
		heatDbSyncName = types.NamespacedName{
			Name:      "heat-db-sync",
			Namespace: namespace,
		}
		heatDbPurgeCronJobName = types.NamespacedName{
			Name:      "heat-db-purge",
			Namespace: namespace,
		}
		err := os.Setenv("OPERATOR_TEMPLATES", "../../templates")
		Expect(err).NotTo(HaveOccurred())
	})

	When("A Heat instance is created", func() {
		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, GetDefaultHeatSpec()))
		})

		It("should have the Spec fields initialized", func() {
			Heat := GetHeat(heatName)
			Expect(Heat.Spec.DatabaseInstance).Should(Equal("openstack"))
			Expect(Heat.Spec.DatabaseAccount).Should(Equal("heat"))
			Expect(Heat.Spec.MessagingBus.Cluster).Should(Equal("rabbitmq"))
			Expect(Heat.Spec.ServiceUser).Should(Equal("heat"))
			Expect(*(Heat.Spec.HeatAPI.Replicas)).Should(Equal(int32(1)))
			Expect(*(Heat.Spec.HeatCfnAPI.Replicas)).Should(Equal(int32(1)))
			Expect(*(Heat.Spec.HeatEngine.Replicas)).Should(Equal(int32(1)))
		})

		It("should have the Status fields initialized", func() {
			Heat := GetHeat(heatName)
			Expect(Heat.Status.Hash).To(BeEmpty())
			Expect(Heat.Status.DatabaseHostname).To(Equal(""))
			Expect(Heat.Status.TransportURLSecret).To(Equal(""))
			Expect(Heat.Status.HeatAPIReadyCount).To(Equal(int32(0)))
			Expect(Heat.Status.HeatCfnAPIReadyCount).To(Equal(int32(0)))
			Expect(Heat.Status.HeatEngineReadyCount).To(Equal(int32(0)))
		})

		It("should have input not ready and unknown Conditions initialized", func() {
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionFalse,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.InputReadyCondition,
				corev1.ConditionFalse,
			)

			for _, cond := range []condition.Type{
				condition.RabbitMqTransportURLReadyCondition,
				condition.MemcachedReadyCondition,
				condition.ServiceConfigReadyCondition,
				condition.DBReadyCondition,
				condition.DBSyncReadyCondition,
				heatv1.HeatStackDomainReadyCondition,
				heatv1.HeatAPIReadyCondition,
				heatv1.HeatCfnAPIReadyCondition,
				heatv1.HeatEngineReadyCondition,
			} {
				th.ExpectCondition(
					heatName,
					ConditionGetterFunc(HeatConditionGetter),
					cond,
					corev1.ConditionUnknown,
				)
			}
		})

		It("should have a finalizer", func() {
			// the reconciler loop adds the finalizer so we have to wait for
			// it to run
			Eventually(func() []string {
				return GetHeat(heatName).Finalizers
			}, timeout, interval).Should(ContainElement("openstack.org/heat"))
		})

		It("should not create a config secret", func() {
			th.AssertSecretDoesNotExist(heatConfigSecretName)
		})
	})

	When("The proper secret is provided", func() {
		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, GetDefaultHeatSpec()))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
		})

		It("should have input ready", func() {
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionFalse,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.InputReadyCondition,
				corev1.ConditionTrue,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.MemcachedReadyCondition,
				corev1.ConditionFalse,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.RabbitMqTransportURLReadyCondition,
				corev1.ConditionUnknown,
			)
		})

		It("should not create a config secret", func() {
			th.AssertSecretDoesNotExist(heatConfigSecretName)
		})
	})

	When("Memcached is available", func() {
		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, GetDefaultHeatSpec()))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
		})

		It("should have memcached ready", func() {
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionFalse,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.MemcachedReadyCondition,
				corev1.ConditionTrue,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.RabbitMqTransportURLReadyCondition,
				corev1.ConditionFalse,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionUnknown,
			)
		})
	})

	When("TransportURL Created", func() {
		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, GetDefaultHeatSpec()))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatMessageBusSecret(namespace, HeatMessageBusSecretName))
			infra.SimulateTransportURLReady(heatTransportURLName)
		})

		It("should have transporturl ready", func() {
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionFalse,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.RabbitMqTransportURLReadyCondition,
				corev1.ConditionTrue,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionUnknown,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.DBSyncReadyCondition,
				corev1.ConditionUnknown,
			)
		})

		It("should not create a config secret", func() {
			th.AssertSecretDoesNotExist(heatConfigSecretName)
		})
	})

	When("keystoneAPI instance is available", func() {
		var keystoneAPIName types.NamespacedName
		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, GetDefaultHeatSpec()))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatMessageBusSecret(namespace, HeatMessageBusSecretName))
			infra.SimulateTransportURLReady(heatTransportURLName)
			keystoneAPIName = keystone.CreateKeystoneAPI(namespace)
			keystoneAPI = keystone.GetKeystoneAPI(keystoneAPIName)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					GetHeat(heatName).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.SimulateMariaDBAccountCompleted(types.NamespacedName{Namespace: namespace, Name: GetHeat(heatName).Spec.DatabaseAccount})
			mariadb.SimulateMariaDBDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})
		})

		It("should have service config ready", func() {
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionFalse,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionFalse,
			)
		})

		It("should create a Secret for heat.conf", func() {
			cm := th.GetSecret(heatConfigSecretName)

			memcacheInstance := infra.GetMemcached(memcachedName)
			heatCfg := string(cm.Data["00-default.conf"])
			Expect(heatCfg).Should(
				ContainSubstring("stack_domain_admin=heat_stack_domain_admin"))
			Expect(heatCfg).Should(
				ContainSubstring("auth_uri=%s/v3/ec2tokens", keystoneAPI.Status.APIEndpoints["internal"]))
			Expect(heatCfg).Should(
				ContainSubstring("auth_url=%s", keystoneAPI.Status.APIEndpoints["internal"]))
			Expect(heatCfg).Should(
				ContainSubstring("www_authenticate_uri=http://keystone-internal.openstack.svc"))
			Expect(heatCfg).Should(
				ContainSubstring("backend = dogpile.cache.memcached"))
			Expect(heatCfg).Should(
				ContainSubstring(fmt.Sprintf("memcache_servers = %s", memcacheInstance.GetMemcachedServerListWithInetString())))
			// [keystone_authtoken] uses the inet-prefixed plain listener list
			// when memcached has no TLS support
			Expect(heatCfg).Should(
				ContainSubstring(fmt.Sprintf("memcached_servers=%s", memcacheInstance.GetMemcachedServerListWithInetString())))
			Expect(heatCfg).Should(
				ContainSubstring("tls_enabled=false"))
			// without TLS no memcache TLS settings should be rendered for
			// [keystone_authtoken], otherwise oslo.cache would try (or silently
			// ignore) TLS against a plaintext server
			Expect(heatCfg).ShouldNot(ContainSubstring("memcache_tls_enabled = true"))
			Expect(heatCfg).ShouldNot(ContainSubstring("memcache_tls_certfile"))
			Expect(heatCfg).ShouldNot(ContainSubstring("memcache_tls_keyfile"))
			Expect(heatCfg).ShouldNot(ContainSubstring("memcache_tls_cafile"))
			Expect(heatCfg).Should(
				ContainSubstring("stack_domain_admin_password=12345678"))
			Expect(string(cm.Data["my.cnf"])).To(
				ContainSubstring("[client]\nssl=0"))
			Expect(string(cm.Data["heat-api-httpd.conf"])).To(
				ContainSubstring(fmt.Sprintf("heat-api-public.%s.svc", heatName.Namespace)))
			Expect(string(cm.Data["heat-cfnapi-httpd.conf"])).To(
				ContainSubstring(fmt.Sprintf("heat-cfnapi-public.%s.svc", heatName.Namespace)))
			Expect(cm.Data).To(HaveKey("heat-api.wsgi"))
			Expect(cm.Data).To(HaveKey("heat-cfnapi.wsgi"))
		})

		It("includes region_name in config when KeystoneAPI has region set", func() {
			const testRegion = "regionTwo"

			keystoneAPI.Status.Region = testRegion
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Status().Update(ctx, keystoneAPI.DeepCopy())).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)

			configSecret := th.GetSecret(heatConfigSecretName)
			Expect(configSecret).ShouldNot(BeNil())
			Expect(configSecret.Data).Should(HaveKey("00-default.conf"))
			configData := string(configSecret.Data["00-default.conf"])

			cfg, err := ini.Load([]byte(configData))
			Expect(err).ShouldNot(HaveOccurred(), "Should be able to parse config as INI")

			section := cfg.Section("keystone_authtoken")
			Expect(section).ShouldNot(BeNil(), "Should find [keystone_authtoken] section")
			Expect(section.Key("region_name").String()).Should(Equal(testRegion))

			section = cfg.Section("DEFAULT")
			Expect(section).ShouldNot(BeNil(), "Should find [DEFAULT] section")
			Expect(section.Key("region_name_for_services").String()).Should(Equal(testRegion))
		})

		It("updates the KeystoneAuthURL if keystone internal endpoint changes", func() {
			newInternalEndpoint := "https://keystone-internal"

			keystone.UpdateKeystoneAPIEndpoint(keystoneAPIName, "internal", newInternalEndpoint)
			logger.Info("Reconfigured")

			Eventually(func(g Gomega) {
				confSecret := th.GetSecret(heatConfigSecretName)
				g.Expect(confSecret).ShouldNot(BeNil())

				conf := string(confSecret.Data["00-default.conf"])
				g.Expect(string(conf)).Should(
					ContainSubstring("auth_url=%s", newInternalEndpoint))
			}, timeout, interval).Should(Succeed())
		})
	})

	When("DB is created", func() {
		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, GetDefaultHeatSpec()))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatMessageBusSecret(namespace, HeatMessageBusSecretName))
			infra.SimulateTransportURLReady(heatTransportURLName)
			keystoneAPI := keystone.CreateKeystoneAPI(namespace)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPI)
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					GetHeat(heatName).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.SimulateMariaDBAccountCompleted(types.NamespacedName{Namespace: namespace, Name: GetHeat(heatName).Spec.DatabaseAccount})
			mariadb.SimulateMariaDBDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})
		})

		It("should have db ready condition", func() {
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionFalse,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.DBReadyCondition,
				corev1.ConditionTrue,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.DBSyncReadyCondition,
				corev1.ConditionFalse,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				heatv1.HeatStackDomainReadyCondition,
				corev1.ConditionUnknown,
			)
		})
	})

	When("DB sync is completed", func() {
		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, GetDefaultHeatSpec()))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatMessageBusSecret(namespace, HeatMessageBusSecretName))
			infra.SimulateTransportURLReady(heatTransportURLName)
			keystoneAPI := keystone.CreateKeystoneAPI(namespace)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPI)
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					GetHeat(heatName).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.SimulateMariaDBAccountCompleted(types.NamespacedName{Namespace: namespace, Name: GetHeat(heatName).Spec.DatabaseAccount})
			mariadb.SimulateMariaDBDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})
			dbSyncJobName := types.NamespacedName{
				Name:      "heat-db-sync",
				Namespace: namespace,
			}
			th.SimulateJobSuccess(dbSyncJobName)
		})

		It("should have db sync ready condition", func() {
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionFalse,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.DBSyncReadyCondition,
				corev1.ConditionTrue,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				heatv1.HeatStackDomainReadyCondition,
				corev1.ConditionFalse,
			)
		})

		It("should have CronJob ready condition and configures DB Purge job", func() {
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.CronJobReadyCondition,
				corev1.ConditionTrue,
			)
			Eventually(func(g Gomega) {
				heat := GetHeat(heatName)
				cron := GetCronJob(heatDbPurgeCronJobName)
				g.Expect(cron.Spec.Schedule).To(Equal(heat.Spec.DBPurge.Schedule))
			}, timeout, interval).Should(Succeed())
		})

		It("should update DB Purge job schedule", func() {
			Eventually(func(g Gomega) {
				heat := GetHeat(heatName)
				heat.Spec.DBPurge.Schedule = "*/30 * * * *"
				g.Expect(k8sClient.Update(ctx, heat)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				heat := GetHeat(heatName)
				cron := GetCronJob(heatDbPurgeCronJobName)
				g.Expect(cron.Spec.Schedule).To(Equal(heat.Spec.DBPurge.Schedule))
			}, timeout, interval).Should(Succeed())
		})
	})

	When("Heat service overrides set endpointURL", func() {
		var lbAnnotation = map[string]any{"metallb.universe.tf/address-pool": "internalapi"}

		BeforeEach(func() {
			spec := GetDefaultHeatSpec()
			for _, api := range []struct{ key, host string }{{"heatAPI", "heat"}, {"heatCfnAPI", "heat-cfn"}} {
				spec[api.key] = map[string]any{
					"override": map[string]any{
						"service": map[string]any{
							"public": map[string]any{
								"endpointURL": "https://" + api.host + ".example.com",
								"metadata":    map[string]any{"annotations": lbAnnotation},
								"spec":        map[string]any{"type": "LoadBalancer"},
							},
							"internal": map[string]any{
								"endpointURL": "https://" + api.host + "-int.example.com",
								"metadata":    map[string]any{"annotations": lbAnnotation},
								"spec":        map[string]any{"type": "LoadBalancer"},
							},
						},
					},
				}
			}
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatMessageBusSecret(namespace, HeatMessageBusSecretName))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					"openstack",
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			apiFixture := setupHeatKeystoneFixture(logger)
			DeferCleanup(apiFixture.Cleanup)
			keystoneAPIName := keystone.CreateKeystoneAPIWithFixture(namespace, apiFixture)
			keystone.UpdateKeystoneAPIEndpoint(keystoneAPIName, "internal", apiFixture.Endpoint())
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, spec))
			infra.SimulateTransportURLReady(heatTransportURLName)
			mariadb.SimulateMariaDBAccountCompleted(types.NamespacedName{Namespace: namespace, Name: GetHeat(heatName).Spec.DatabaseAccount})
			mariadb.SimulateMariaDBDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})
			th.SimulateJobSuccess(heatDbSyncName)
			// The controller creates the Services one by one and stops at the first
			// LoadBalancer without an IP, so give every one an IP as it appears.
			Eventually(func(g Gomega) {
				var missing []string
				for _, svcName := range []string{"heat-api-internal", "heat-cfnapi-internal", "heat-api-public", "heat-cfnapi-public"} {
					svc := &corev1.Service{}
					if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: svcName}, svc); err != nil {
						missing = append(missing, svcName)
						continue
					}
					if len(svc.Status.LoadBalancer.Ingress) == 0 {
						svc.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{IP: "1.1.1.1"}}
						g.Expect(k8sClient.Status().Update(ctx, svc)).To(Succeed())
					}
				}
				g.Expect(missing).To(BeEmpty())
			}, 20*time.Second, interval).Should(Succeed())
			simulateHeatSubServicesReady(heatName)
		})

		It("renders ServerName/ServerAlias for every API vhost", func() {
			Eventually(func(g Gomega) {
				cm := th.GetSecret(heatConfigSecretName)
				for _, c := range []struct{ file, svc, pub, intl string }{
					{"heat-api-httpd.conf", "heat-api", "heat.example.com", "heat-int.example.com"},
					{"heat-cfnapi-httpd.conf", "heat-cfnapi", "heat-cfn.example.com", "heat-cfn-int.example.com"},
				} {
					conf := string(cm.Data[c.file])
					g.Expect(conf).To(ContainSubstring("ServerName " + c.pub))
					g.Expect(conf).To(ContainSubstring("ServerName " + c.intl))
					for _, e := range []string{"public", "internal"} {
						g.Expect(conf).To(ContainSubstring(fmt.Sprintf("ServerAlias %s-%s.%s.svc\n", c.svc, e, namespace)))
					}
					// short + cluster FQDN alias per endpoint
					g.Expect(strings.Count(conf, "ServerAlias")).To(Equal(4))
				}
			}, timeout, interval).Should(Succeed())
		})

		It("names every API Service port bare and keeps the object names", func() {
			for _, svcName := range []string{"heat-api", "heat-cfnapi"} {
				for _, endpoint := range []string{"public", "internal"} {
					Eventually(func(g Gomega) {
						svc := &corev1.Service{}
						g.Expect(k8sClient.Get(ctx, types.NamespacedName{
							Namespace: namespace, Name: svcName + "-" + endpoint}, svc)).To(Succeed())
						g.Expect(svc.Spec.Ports).To(HaveLen(1))
						g.Expect(svc.Spec.Ports[0].Name).To(Equal(endpoint))
					}, timeout, interval).Should(Succeed())
				}
			}
		})

		It("does not set the dnsmasq hostname annotation on public LoadBalancer Services", func() {
			for _, svcName := range []string{"heat-api", "heat-cfnapi"} {
				Eventually(func(g Gomega) {
					svc := &corev1.Service{}
					g.Expect(k8sClient.Get(ctx, types.NamespacedName{
						Namespace: namespace, Name: svcName + "-public"}, svc)).To(Succeed())
					g.Expect(svc.Spec.Type).To(Equal(corev1.ServiceTypeLoadBalancer))
					g.Expect(svc.Annotations).NotTo(HaveKey(service.AnnotationHostnameKey))
				}, timeout, interval).Should(Succeed())
			}
		})

		It("keeps the in-cluster dnsmasq hostname on LoadBalancer Services", func() {
			for _, svcName := range []string{"heat-api", "heat-cfnapi"} {
				Eventually(func(g Gomega) {
					svc := &corev1.Service{}
					g.Expect(k8sClient.Get(ctx, types.NamespacedName{
						Namespace: namespace, Name: svcName + "-internal"}, svc)).To(Succeed())
					g.Expect(svc.Annotations).To(HaveKeyWithValue(
						service.AnnotationHostnameKey, fmt.Sprintf("%s-internal.%s.svc", svcName, namespace)))
				}, timeout, interval).Should(Succeed())
			}
		})

		It("drops the dnsmasq hostname annotation when the internal endpoint is switched to ClusterIP", func() {
			Eventually(func(g Gomega) {
				instance := GetHeat(heatName)
				for _, overrides := range []map[service.Endpoint]service.RoutedOverrideSpec{
					instance.Spec.HeatAPI.Override.Service, instance.Spec.HeatCfnAPI.Override.Service} {
					o := overrides[service.EndpointInternal]
					o.Spec = nil
					overrides[service.EndpointInternal] = o
				}
				g.Expect(k8sClient.Update(ctx, instance)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			for _, svcName := range []string{"heat-api", "heat-cfnapi"} {
				Eventually(func(g Gomega) {
					svc := &corev1.Service{}
					g.Expect(k8sClient.Get(ctx, types.NamespacedName{
						Namespace: namespace, Name: svcName + "-internal"}, svc)).To(Succeed())
					g.Expect(svc.Spec.Type).To(Equal(corev1.ServiceTypeClusterIP))
					g.Expect(svc.Annotations).NotTo(HaveKey(service.AnnotationHostnameKey))
				}, timeout, interval).Should(Succeed())
			}
		})

		It("drops a stale dnsmasq hostname annotation when the public endpoint is switched to ClusterIP", func() {
			Eventually(func(g Gomega) {
				instance := GetHeat(heatName)
				for _, overrides := range []map[service.Endpoint]service.RoutedOverrideSpec{
					instance.Spec.HeatAPI.Override.Service, instance.Spec.HeatCfnAPI.Override.Service} {
					o := overrides[service.EndpointPublic]
					o.Spec = nil
					overrides[service.EndpointPublic] = o
				}
				g.Expect(k8sClient.Update(ctx, instance)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			for _, svcName := range []string{"heat-api", "heat-cfnapi"} {
				name := types.NamespacedName{Namespace: namespace, Name: svcName + "-public"}
				// inject the stale annotation once the Service is ClusterIP, so only
				// the ClusterIP path can remove it
				Eventually(func(g Gomega) {
					svc := &corev1.Service{}
					g.Expect(k8sClient.Get(ctx, name, svc)).To(Succeed())
					g.Expect(svc.Spec.Type).To(Equal(corev1.ServiceTypeClusterIP))
					if svc.Annotations == nil {
						svc.Annotations = map[string]string{}
					}
					svc.Annotations[service.AnnotationHostnameKey] = "stale.example.com"
					g.Expect(k8sClient.Update(ctx, svc)).To(Succeed())
				}, timeout, interval).Should(Succeed())
				Eventually(func(g Gomega) {
					svc := &corev1.Service{}
					g.Expect(k8sClient.Get(ctx, name, svc)).To(Succeed())
					g.Expect(svc.Annotations).NotTo(HaveKey(service.AnnotationHostnameKey))
				}, timeout, interval).Should(Succeed())
			}
		})
	})

	When("A Heat instance is created without DB", func() {
		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, GetDefaultHeatSpec()))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
		})

		It("dbPurge cronJob does not exist yet", func() {
			AssertCronJobDoesNotExist(heatDbPurgeCronJobName)
		})
	})

	When("heatAPI is configured with CA bundle", func() {
		BeforeEach(func() {
			spec := GetDefaultHeatSpec()
			heatAPI := GetDefaultHeatAPISpec()
			heatAPI["tls"] = map[string]any{ //nolint:gosec
				"caBundleSecretName": "combined-ca-bundle",
			}
			spec["heatAPI"] = heatAPI
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, spec))

			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			// memcached instance support tls
			infra.SimulateTLSMemcachedReady(memcachedName)
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatMessageBusSecret(namespace, HeatMessageBusSecretName))
			infra.SimulateTransportURLReady(heatTransportURLName)
			keystoneAPIName := keystone.CreateKeystoneAPI(namespace)
			keystoneAPI = keystone.GetKeystoneAPI(keystoneAPIName)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					GetHeat(heatName).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.SimulateMariaDBAccountCompleted(types.NamespacedName{Namespace: namespace, Name: GetHeat(heatName).Spec.DatabaseAccount})
			// db supports tls
			mariadb.SimulateMariaDBTLSDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})
		})

		It("should have service config ready", func() {
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionFalse,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionFalse,
			)
		})

		It("should create a Secret for heat.conf with memcached + DB using tls connection", func() {
			cm := th.GetSecret(heatConfigSecretName)

			memcacheInstance := infra.GetMemcached(memcachedName)
			heatCfg := string(cm.Data["00-default.conf"])
			Expect(heatCfg).Should(
				ContainSubstring("backend = oslo_cache.memcache_pool"))
			Expect(heatCfg).Should(
				ContainSubstring(fmt.Sprintf("memcache_servers = %s", memcacheInstance.GetMemcachedServerListString())))
			Expect(heatCfg).Should(
				ContainSubstring(fmt.Sprintf("memcached_servers=%s", memcacheInstance.GetMemcachedServerListString())))
			Expect(heatCfg).Should(
				ContainSubstring("tls_enabled=true"))
			// [keystone_authtoken] enables memcache TLS whenever memcached has
			// TLS support (base TLS), regardless of MTLS
			Expect(heatCfg).Should(
				ContainSubstring("memcache_tls_enabled = true"))
			Expect(string(cm.Data["my.cnf"])).To(
				ContainSubstring("[client]\nssl-ca=/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem\nssl=1"))
		})
	})

	When("heatAPI is configured with MTLS memcached", func() {
		BeforeEach(func() {
			spec := GetDefaultHeatSpec()
			heatAPI := GetDefaultHeatAPISpec()
			heatAPI["tls"] = map[string]any{ //nolint:gosec
				"caBundleSecretName": "combined-ca-bundle",
			}
			spec["heatAPI"] = heatAPI
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, spec))

			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMTLSMemcached(namespace, "memcached", memcachedSpec))
			// memcached instance supports TLS and MTLS auth
			infra.SimulateMTLSMemcachedReady(memcachedName)
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatMessageBusSecret(namespace, HeatMessageBusSecretName))
			infra.SimulateTransportURLReady(heatTransportURLName)
			keystoneAPIName := keystone.CreateKeystoneAPI(namespace)
			keystoneAPI = keystone.GetKeystoneAPI(keystoneAPIName)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					GetHeat(heatName).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.SimulateMariaDBAccountCompleted(types.NamespacedName{Namespace: namespace, Name: GetHeat(heatName).Spec.DatabaseAccount})
			// db supports tls
			mariadb.SimulateMariaDBTLSDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})
		})

		It("renders the MTLS cert settings in [keystone_authtoken]", func() {
			cm := th.GetSecret(heatConfigSecretName)

			memcacheInstance := infra.GetMemcached(memcachedName)
			heatCfg := string(cm.Data["00-default.conf"])
			Expect(heatCfg).Should(
				ContainSubstring(fmt.Sprintf("memcached_servers=%s", memcacheInstance.GetMemcachedServerListString())))
			Expect(heatCfg).Should(
				ContainSubstring("tls_enabled=true"))
			Expect(heatCfg).Should(
				ContainSubstring("memcache_tls_enabled = true"))
			Expect(heatCfg).Should(
				ContainSubstring(fmt.Sprintf("memcache_tls_certfile = %s", memcachedv1.CertMountPath())))
			Expect(heatCfg).Should(
				ContainSubstring(fmt.Sprintf("memcache_tls_keyfile = %s", memcachedv1.KeyMountPath())))
			Expect(heatCfg).Should(
				ContainSubstring(fmt.Sprintf("memcache_tls_cafile = %s", memcachedv1.CaMountPath())))
		})
	})

	When("heatAPI is created with nodeSelector", func() {
		BeforeEach(func() {
			spec := GetDefaultHeatSpec()
			spec["nodeSelector"] = map[string]any{
				"foo": "bar",
			}
			heatAPI := GetDefaultHeatAPISpec()
			spec["heatAPI"] = heatAPI
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, spec))

			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatMessageBusSecret(namespace, HeatMessageBusSecretName))
			infra.SimulateTransportURLReady(heatTransportURLName)
			keystoneAPIName := keystone.CreateKeystoneAPI(namespace)
			keystoneAPI = keystone.GetKeystoneAPI(keystoneAPIName)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					GetHeat(heatName).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.SimulateMariaDBAccountCompleted(types.NamespacedName{Namespace: namespace, Name: GetHeat(heatName).Spec.DatabaseAccount})
			mariadb.SimulateMariaDBDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})
			th.SimulateJobSuccess(heatDbSyncName)
			// TODO: assert deployment once it's supported in the tests
		})

		It("sets nodeSelector in resource specs", func() {
			Eventually(func(g Gomega) {
				g.Expect(th.GetJob(heatDbSyncName).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(GetCronJob(heatDbPurgeCronJobName).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
			}, timeout, interval).Should(Succeed())
		})

		It("updates nodeSelector in resource specs when changed", func() {
			Eventually(func(g Gomega) {
				g.Expect(th.GetJob(heatDbSyncName).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(GetCronJob(heatDbPurgeCronJobName).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				heat := GetHeat(heatName)
				newNodeSelector := map[string]string{
					"foo2": "bar2",
				}
				heat.Spec.NodeSelector = &newNodeSelector
				g.Expect(k8sClient.Update(ctx, heat)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				g.Expect(th.GetJob(heatDbSyncName).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo2": "bar2"}))
			}, timeout, interval).Should(Succeed())
			th.SimulateJobSuccess(heatDbSyncName)

			Eventually(func(g Gomega) {
				g.Expect(GetCronJob(heatDbPurgeCronJobName).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo2": "bar2"}))
			}, timeout, interval).Should(Succeed())
		})

		It("removes nodeSelector from resource specs when cleared", func() {
			Eventually(func(g Gomega) {
				g.Expect(th.GetJob(heatDbSyncName).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(GetCronJob(heatDbPurgeCronJobName).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				heat := GetHeat(heatName)
				emptyNodeSelector := map[string]string{}
				heat.Spec.NodeSelector = &emptyNodeSelector
				g.Expect(k8sClient.Update(ctx, heat)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				g.Expect(th.GetJob(heatDbSyncName).Spec.Template.Spec.NodeSelector).To(BeNil())
			}, timeout, interval).Should(Succeed())
			th.SimulateJobSuccess(heatDbSyncName)

			Eventually(func(g Gomega) {
				g.Expect(GetCronJob(heatDbPurgeCronJobName).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(BeNil())
			}, timeout, interval).Should(Succeed())
		})

		It("removes nodeSelector from resource specs when nilled", func() {
			Eventually(func(g Gomega) {
				g.Expect(th.GetJob(heatDbSyncName).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(GetCronJob(heatDbPurgeCronJobName).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				heat := GetHeat(heatName)
				heat.Spec.NodeSelector = nil
				g.Expect(k8sClient.Update(ctx, heat)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				g.Expect(th.GetJob(heatDbSyncName).Spec.Template.Spec.NodeSelector).To(BeNil())
			}, timeout, interval).Should(Succeed())
			th.SimulateJobSuccess(heatDbSyncName)

			Eventually(func(g Gomega) {
				g.Expect(GetCronJob(heatDbPurgeCronJobName).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(BeNil())
			}, timeout, interval).Should(Succeed())
		})
	})

	// Run MariaDBAccount suite tests.  these are pre-packaged ginkgo tests
	// that exercise standard account create / update patterns that should be
	// common to all controllers that ensure MariaDBAccount CRs.
	mariadbSuite := &mariadb_test.MariaDBTestHarness{
		PopulateHarness: func(harness *mariadb_test.MariaDBTestHarness) {
			harness.Setup(
				"Heat",
				heatName.Namespace,
				heat.DatabaseName,
				"openstack.org/heat",
				mariadb, timeout, interval,
			)
		},

		// Generate a fully running service given an accountName
		// needs to make it all the way to the end where the mariadb finalizers
		// are removed from unused accounts since that's part of what we are testing
		SetupCR: func(accountName types.NamespacedName) {
			spec := GetDefaultHeatSpec()
			spec["databaseAccount"] = accountName.Name

			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, spec))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatMessageBusSecret(namespace, HeatMessageBusSecretName))
			infra.SimulateTransportURLReady(heatTransportURLName)
			keystoneAPIName := keystone.CreateKeystoneAPI(namespace)
			keystoneAPI = keystone.GetKeystoneAPI(keystoneAPIName)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					GetHeat(heatName).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.SimulateMariaDBAccountCompleted(accountName)
			mariadb.SimulateMariaDBDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})

			dbSyncJobName := types.NamespacedName{
				Name:      "heat-db-sync",
				Namespace: namespace,
			}
			th.SimulateJobSuccess(dbSyncJobName)

			// TODO(zzzeek) we would prefer to simulate everything else here
			// so we can get to the end of reconcile:
			// * ensureStackDomain passes
			// * engineDeploymentCreateOrUpdate passes
			// * apiDeploymentCreateOrUpdate passes
			// * cfnapiDeploymentCreateOrUpdate

			// then in heat_controller we can move
			// DeleteUnusedMariaDBAccountFinalizers to the end of the reconcile
			// method.
		},
		// Change the account name in the service to a new name
		UpdateAccount: func(newAccountName types.NamespacedName) {

			Eventually(func(g Gomega) {
				heat := GetHeat(heatName)
				heat.Spec.DatabaseAccount = newAccountName.Name
				g.Expect(th.K8sClient.Update(ctx, heat)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

		},
		// delete the CR instance to exercise finalizer removal
		DeleteCR: func() {
			th.DeleteInstance(GetHeat(heatName))
		},
	}

	mariadbSuite.RunBasicSuite()

	mariadbSuite.RunURLAssertSuite(func(_ types.NamespacedName, username string, password string) {
		Eventually(func(g Gomega) {
			cm := th.GetSecret(heatConfigSecretName)

			conf := cm.Data["00-default.conf"]

			g.Expect(string(conf)).Should(
				ContainSubstring(fmt.Sprintf("connection=mysql+pymysql://%s:%s@hostname-for-openstack.%s.svc/heat?read_default_file=/etc/my.cnf",
					username, password, namespace)))

		}).Should(Succeed())

	})

	// TODO(zzzeek) we can also do a CONFIG_HASH test here if we have fixtures
	// that simulate a full deployment
	/* mariadbSuite.RunConfigHashSuite(func() string {
		deployment := th.GetDeployment(names.DeploymentName)
		return GetEnvVarValue(deployment.Spec.Template.Spec.Containers[0].Env, "CONFIG_HASH", "")
	})*/

	When("HeatAuthEncryptionKey is too short", func() {

		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, GetDefaultHeatSpec()))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatMessageBusSecret(namespace, HeatMessageBusSecretName))
			infra.SimulateTransportURLReady(heatTransportURLName)
			keystoneAPI := keystone.CreateKeystoneAPI(namespace)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPI)
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					GetHeat(heatName).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.SimulateMariaDBAccountCompleted(types.NamespacedName{Namespace: namespace, Name: GetHeat(heatName).Spec.DatabaseAccount})
			mariadb.SimulateMariaDBDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})
			dbSyncJobName := types.NamespacedName{
				Name:      "heat-db-sync",
				Namespace: namespace,
			}
			th.SimulateJobSuccess(dbSyncJobName)

		})

		It("Should complain about the Key length", func() {
			Eventually(func(g Gomega) {
				heat := GetHeat(heatName)
				heat.Spec.PasswordSelectors.AuthEncryptionKey = "TooShortAuthEncKey"
				g.Expect(th.K8sClient.Update(ctx, heat)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			th.ExpectCondition(
				heatName,
				ConditionGetterFunc(HeatConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionFalse,
			)

			conditions := HeatConditionGetter(heatName)
			message := &conditions.Get(condition.ServiceConfigReadyCondition).Message
			Expect(*message).Should(ContainSubstring("AuthEncryptionKey must be at least 32 characters"))
		})
	})

	When("Quorum queues are enabled", func() {
		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, GetDefaultHeatSpec()))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
			DeferCleanup(
				k8sClient.Delete, ctx, infra.CreateTransportURLSecret(namespace, HeatMessageBusSecretName, true))
			infra.SimulateTransportURLReady(heatTransportURLName)
			keystoneAPIName := keystone.CreateKeystoneAPI(namespace)
			keystoneAPI = keystone.GetKeystoneAPI(keystoneAPIName)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					GetHeat(heatName).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.SimulateMariaDBAccountCompleted(types.NamespacedName{Namespace: namespace, Name: GetHeat(heatName).Spec.DatabaseAccount})
			mariadb.SimulateMariaDBDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})
		})

		It("should generate config with quorum queue settings", func() {
			Eventually(func(g Gomega) {
				cm := th.GetSecret(heatConfigSecretName)
				g.Expect(cm).ShouldNot(BeNil())

				heatCfg := string(cm.Data["00-default.conf"])
				g.Expect(heatCfg).Should(ContainSubstring("[oslo_messaging_rabbit]"))
				g.Expect(heatCfg).Should(ContainSubstring("rabbit_quorum_queue=true"))
				g.Expect(heatCfg).Should(ContainSubstring("rabbit_transient_quorum_queue=true"))
				g.Expect(heatCfg).Should(ContainSubstring("amqp_durable_queues=true"))
			}, timeout, interval).Should(Succeed())
		})
	})

	When("Quorum queues are toggled from disabled to enabled", func() {
		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, GetDefaultHeatSpec()))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
			DeferCleanup(
				k8sClient.Delete, ctx, infra.CreateTransportURLSecret(namespace, HeatMessageBusSecretName, false))
			infra.SimulateTransportURLReady(heatTransportURLName)
			keystoneAPIName := keystone.CreateKeystoneAPI(namespace)
			keystoneAPI = keystone.GetKeystoneAPI(keystoneAPIName)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					GetHeat(heatName).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.SimulateMariaDBAccountCompleted(types.NamespacedName{Namespace: namespace, Name: GetHeat(heatName).Spec.DatabaseAccount})
			mariadb.SimulateMariaDBDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})
		})

		It("should first generate config without quorum queue settings, then with quorum queue settings after enabling", func() {
			// Step 1: Verify quorum queues are initially disabled
			Eventually(func(g Gomega) {
				cm := th.GetSecret(heatConfigSecretName)
				g.Expect(cm).ShouldNot(BeNil())

				heatCfg := string(cm.Data["00-default.conf"])
				g.Expect(heatCfg).ShouldNot(ContainSubstring("rabbit_quorum_queue=true"))
				g.Expect(heatCfg).ShouldNot(ContainSubstring("rabbit_transient_quorum_queue=true"))
				g.Expect(heatCfg).ShouldNot(ContainSubstring("amqp_durable_queues=true"))
			}, timeout, interval).Should(Succeed())

			// Step 2: Enable quorum queues by updating the transport URL secret
			Eventually(func(g Gomega) {
				transportSecret := &corev1.Secret{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{
					Namespace: namespace,
					Name:      HeatMessageBusSecretName,
				}, transportSecret)).Should(Succeed())

				transportSecret.Data["quorumqueues"] = []byte("true")
				g.Expect(k8sClient.Update(ctx, transportSecret)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			// Step 3: Verify quorum queues are now enabled in the configuration
			// The controller should detect the secret change and regenerate the config
			Eventually(func(g Gomega) {
				cm := th.GetSecret(heatConfigSecretName)
				g.Expect(cm).ShouldNot(BeNil())

				heatCfg := string(cm.Data["00-default.conf"])
				g.Expect(heatCfg).Should(ContainSubstring("[oslo_messaging_rabbit]"))
				g.Expect(heatCfg).Should(ContainSubstring("rabbit_quorum_queue=true"))
				g.Expect(heatCfg).Should(ContainSubstring("rabbit_transient_quorum_queue=true"))
				g.Expect(heatCfg).Should(ContainSubstring("amqp_durable_queues=true"))
			}, time.Second*30, interval).Should(Succeed())
		})
	})

	When("Quorum queues field is missing", func() {
		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, GetDefaultHeatSpec()))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatMessageBusSecret(namespace, HeatMessageBusSecretName))
			infra.SimulateTransportURLReady(heatTransportURLName)
			keystoneAPIName := keystone.CreateKeystoneAPI(namespace)
			keystoneAPI = keystone.GetKeystoneAPI(keystoneAPIName)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					GetHeat(heatName).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.SimulateMariaDBAccountCompleted(types.NamespacedName{Namespace: namespace, Name: GetHeat(heatName).Spec.DatabaseAccount})
			mariadb.SimulateMariaDBDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})
		})

		It("should generate config without quorum queue settings", func() {
			Eventually(func(g Gomega) {
				cm := th.GetSecret(heatConfigSecretName)
				g.Expect(cm).ShouldNot(BeNil())

				heatCfg := string(cm.Data["00-default.conf"])
				g.Expect(heatCfg).ShouldNot(ContainSubstring("rabbit_quorum_queue=true"))
				g.Expect(heatCfg).ShouldNot(ContainSubstring("rabbit_transient_quorum_queue=true"))
				g.Expect(heatCfg).ShouldNot(ContainSubstring("amqp_durable_queues=true"))
			}, timeout, interval).Should(Succeed())
		})
	})

	When("A Heat instance is created with default RabbitMQ settings", func() {
		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, GetDefaultHeatSpec()))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
		})

		It("should create a TransportURL without custom user/vhost", func() {
			transportURL := GetTransportURL(heatTransportURLName)
			Expect(transportURL.Spec.RabbitmqClusterName).Should(Equal("rabbitmq"))
			Expect(transportURL.Spec.Username).Should(Equal(""))
			Expect(transportURL.Spec.Vhost).Should(Equal(""))
		})
	})

	When("A Heat instance is created with custom RabbitMQ settings", func() {
		BeforeEach(func() {
			customUser := "heat"
			customVHost := "/heat"
			spec := GetHeatSpecWithRabbitMQ(&customUser, &customVHost)
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, spec))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
		})

		It("should create a TransportURL with custom user and vhost", func() {
			transportURL := GetTransportURL(heatTransportURLName)
			Expect(transportURL.Spec.RabbitmqClusterName).Should(Equal("rabbitmq"))
			Expect(transportURL.Spec.Username).Should(Equal("heat"))
			Expect(transportURL.Spec.Vhost).Should(Equal("/heat"))
		})
	})

	When("A Heat instance is created with only custom RabbitMQ user", func() {
		BeforeEach(func() {
			customUser := "heat"
			spec := GetHeatSpecWithRabbitMQ(&customUser, nil)
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, spec))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
		})

		It("should create a TransportURL with custom user only", func() {
			transportURL := GetTransportURL(heatTransportURLName)
			Expect(transportURL.Spec.RabbitmqClusterName).Should(Equal("rabbitmq"))
			Expect(transportURL.Spec.Username).Should(Equal("heat"))
			Expect(transportURL.Spec.Vhost).Should(Equal(""))
		})
	})

	When("A Heat instance is created with only custom RabbitMQ vhost", func() {
		BeforeEach(func() {
			customVHost := "/heat"
			spec := GetHeatSpecWithRabbitMQ(nil, &customVHost)
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, spec))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
		})

		It("should create a TransportURL with custom vhost only", func() {
			transportURL := GetTransportURL(heatTransportURLName)
			Expect(transportURL.Spec.RabbitmqClusterName).Should(Equal("rabbitmq"))
			Expect(transportURL.Spec.Username).Should(Equal(""))
			Expect(transportURL.Spec.Vhost).Should(Equal("/heat"))
		})
	})

	When("A Heat instance is created with notificationsBus configured", func() {
		BeforeEach(func() {
			notificationsCluster := "notifications-rabbitmq"
			notificationsUser := "heat-notifications"
			notificationsVHost := "/notifications"
			spec := GetHeatSpecWithNotificationsBus(&notificationsCluster, &notificationsUser, &notificationsVHost)
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, spec))
		})

		It("should have notificationsBus spec configured correctly", func() {
			heat := GetHeat(heatName)
			Expect(heat.Spec.NotificationsBus).ShouldNot(BeNil())
			Expect(heat.Spec.NotificationsBus.Cluster).Should(Equal("notifications-rabbitmq"))
			Expect(heat.Spec.NotificationsBus.User).Should(Equal("heat-notifications"))
			Expect(heat.Spec.NotificationsBus.Vhost).Should(Equal("/notifications"))
		})
	})

	When("Heat starts with notifications enabled and then disables them", func() {
		BeforeEach(func() {
			notificationsCluster := "notifications-rabbitmq"
			notificationsUser := "heat-notifications"
			notificationsVHost := "/notifications"
			spec := GetHeatSpecWithNotificationsBus(&notificationsCluster, &notificationsUser, &notificationsVHost)

			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, SecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)

			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatMessageBusSecret(namespace, HeatMessageBusSecretName))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatMessageBusSecret(namespace, "notifications-rabbitmq-secret"))

			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					"openstack",
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			apiFixture := setupHeatKeystoneFixture(logger)
			DeferCleanup(apiFixture.Cleanup)
			keystoneAPIName := keystone.CreateKeystoneAPIWithFixture(namespace, apiFixture)
			keystone.UpdateKeystoneAPIEndpoint(keystoneAPIName, "internal", apiFixture.Endpoint())
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)

			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, spec))

			infra.SimulateTransportURLReady(heatTransportURLName)

			notificationsTransportURLName := types.NamespacedName{
				Namespace: namespace,
				Name:      heatName.Name + "-heat-notifications-transport",
			}
			Eventually(func() error {
				return k8sClient.Get(ctx, notificationsTransportURLName, &rabbitmqv1.TransportURL{})
			}, timeout, interval).Should(Succeed())
			infra.SimulateTransportURLReady(notificationsTransportURLName)

			mariadb.SimulateMariaDBAccountCompleted(types.NamespacedName{Namespace: namespace, Name: GetHeat(heatName).Spec.DatabaseAccount})
			mariadb.SimulateMariaDBDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})
			th.SimulateJobSuccess(heatDbSyncName)
			simulateHeatSubServicesReady(heatName)
		})

		It("should initially have notifications enabled", func() {
			Eventually(func(g Gomega) {
				heat := GetHeat(heatName)
				g.Expect(heat.Status.NotificationsTransportURLSecret).ToNot(BeEmpty())
			}, timeout, interval).Should(Succeed())
		})

		It("should disable notifications when notificationsBus is removed", func() {
			// Verify notifications are initially enabled
			Eventually(func(g Gomega) {
				heat := GetHeat(heatName)
				g.Expect(heat.Status.NotificationsTransportURLSecret).ToNot(BeEmpty())
			}, timeout, interval).Should(Succeed())

			// Update the Heat spec to remove notificationsBus
			Eventually(func(g Gomega) {
				heat := GetHeat(heatName)
				heat.Spec.NotificationsBus = nil
				g.Expect(k8sClient.Update(ctx, heat)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			// Wait for notifications to be disabled. Teardown of the
			// notifications TransportURL/secret is now deferred until every
			// sub-service has rolled out the config that no longer references
			// the bus (allServicesReady). Re-drive the full readiness chain for
			// the rolled generation on each iteration so allServicesReady flips
			// true, then assert the secret ref is released.
			Eventually(func(g Gomega) {
				for _, depName := range []string{"heat-api", "heat-cfnapi", "heat-engine"} {
					th.SimulateDeploymentReplicaReady(types.NamespacedName{
						Namespace: namespace,
						Name:      depName,
					})
				}
				simulateHeatSubCRReady(g, heatName)
				keystone.SimulateKeystoneServiceReady(types.NamespacedName{
					Namespace: namespace,
					Name:      heat.ServiceName,
				})
				keystone.SimulateKeystoneEndpointReady(types.NamespacedName{
					Namespace: namespace,
					Name:      heat.ServiceName,
				})
				keystone.SimulateKeystoneServiceReady(types.NamespacedName{
					Namespace: namespace,
					Name:      heat.CfnServiceName,
				})
				keystone.SimulateKeystoneEndpointReady(types.NamespacedName{
					Namespace: namespace,
					Name:      heat.CfnServiceName,
				})

				h := GetHeat(heatName)
				if h.Annotations == nil {
					h.Annotations = map[string]string{}
				}
				h.Annotations["test-reconcile-trigger"] = fmt.Sprintf("%d", time.Now().UnixNano())
				g.Expect(k8sClient.Update(ctx, h)).To(Succeed())

				g.Expect(GetHeat(heatName).Status.NotificationsTransportURLSecret).To(BeEmpty())
			}, timeout, interval).Should(Succeed())
		})
	})

	When("An ApplicationCredential is created for Heat", func() {
		var (
			acName                string
			acSecretName          string
			servicePasswordSecret string
			passwordSelector      string
			heatDatabase          types.NamespacedName
		)
		BeforeEach(func() {
			servicePasswordSecret = "ac-test-osp-secret" //nolint:gosec // G101
			passwordSelector = "HeatPassword"

			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatMessageBusSecret(namespace, HeatMessageBusSecretName))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, servicePasswordSecret))

			acName = fmt.Sprintf("ac-%s", heat.ServiceName)
			acSecretName = acName + "-secret"
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: heatName.Namespace,
					Name:      acSecretName,
				},
				Data: map[string][]byte{
					keystonev1.ACIDSecretKey:     []byte("test-ac-id"),
					keystonev1.ACSecretSecretKey: []byte("test-ac-secret"),
				},
			}
			DeferCleanup(k8sClient.Delete, ctx, secret)
			Expect(k8sClient.Create(ctx, secret)).To(Succeed())

			spec := GetDefaultHeatSpec()
			spec["secret"] = servicePasswordSecret
			spec["auth"] = map[string]interface{}{
				"applicationCredentialSecret": acSecretName,
			}
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, spec))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					GetHeat(heatName).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(namespace))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)

			heatDatabase = types.NamespacedName{
				Namespace: namespace,
				Name:      GetHeat(heatName).Spec.DatabaseAccount,
			}
			// Create MariaDB account and database
			acc, accSecret := mariadb.CreateMariaDBAccountAndSecret(heatDatabase, mariadbv1.MariaDBAccountSpec{})
			DeferCleanup(k8sClient.Delete, ctx, acc)
			DeferCleanup(k8sClient.Delete, ctx, accSecret)

			ac := &keystonev1.KeystoneApplicationCredential{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: namespace,
					Name:      acName,
				},
				Spec: keystonev1.KeystoneApplicationCredentialSpec{
					UserName:         heat.ServiceName,
					Secret:           servicePasswordSecret,
					PasswordSelector: passwordSelector,
					Roles:            []string{"admin", "member"},
					AccessRules:      []keystonev1.ACRule{{Service: "identity", Method: "POST", Path: "/auth/tokens"}},
					ExpirationDays:   30,
					GracePeriodDays:  5,
				},
			}
			DeferCleanup(k8sClient.Delete, ctx, ac)
			Expect(k8sClient.Create(ctx, ac)).To(Succeed())

			fetched := &keystonev1.KeystoneApplicationCredential{}
			key := types.NamespacedName{Namespace: ac.Namespace, Name: ac.Name}
			Expect(k8sClient.Get(ctx, key, fetched)).To(Succeed())

			fetched.Status.SecretName = acSecretName
			now := metav1.Now()
			readyCond := condition.Condition{
				Type:               condition.ReadyCondition,
				Status:             corev1.ConditionTrue,
				Reason:             condition.ReadyReason,
				Message:            condition.ReadyMessage,
				LastTransitionTime: now,
			}
			fetched.Status.Conditions = condition.Conditions{readyCond}
			Expect(k8sClient.Status().Update(ctx, fetched)).To(Succeed())

			infra.SimulateTransportURLReady(heatTransportURLName)
			mariadb.SimulateMariaDBAccountCompleted(heatDatabase)
			mariadb.SimulateMariaDBDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})

			th.SimulateJobSuccess(heatDbSyncName)
		})

		It("should render ApplicationCredential auth in Heat config", func() {
			Eventually(func(g Gomega) {
				api := GetHeat(heatName)
				g.Expect(api).NotTo(BeNil())
				g.Expect(api.Spec.Auth.ApplicationCredentialSecret).To(Equal(acSecretName))
			}, timeout, interval).Should(Succeed())

			// Check Heat config secret for AC auth
			Eventually(func(g Gomega) {
				cfgSecret := th.GetSecret(heatConfigSecretName)
				g.Expect(cfgSecret).NotTo(BeNil())

				conf := string(cfgSecret.Data["00-default.conf"])

				// AC auth is configured
				g.Expect(conf).To(ContainSubstring("auth_type = v3applicationcredential"))
				g.Expect(conf).To(ContainSubstring("application_credential_id = test-ac-id"))
				g.Expect(conf).To(ContainSubstring("application_credential_secret = test-ac-secret"))

				// Password auth fields should not be present
				g.Expect(conf).NotTo(ContainSubstring("auth_type = password"))
				g.Expect(conf).NotTo(ContainSubstring("username = heat"))
				g.Expect(conf).NotTo(ContainSubstring("project_name = service"))
			}, timeout, interval).Should(Succeed())
		})
	})

	When("TransportURL consumer finalizer is managed", func() {
		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx,
				CreateHeatMessageBusSecret(namespace, HeatMessageBusSecretName))
			DeferCleanup(k8sClient.Delete, ctx,
				CreateHeatSecret(namespace, SecretName))
			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, GetDefaultHeatSpec()))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					GetHeat(heatName).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)

			heatDatabase := types.NamespacedName{
				Namespace: namespace,
				Name:      GetHeat(heatName).Spec.DatabaseAccount,
			}
			acc, accSecret := mariadb.CreateMariaDBAccountAndSecret(heatDatabase, mariadbv1.MariaDBAccountSpec{})
			DeferCleanup(k8sClient.Delete, ctx, acc)
			DeferCleanup(k8sClient.Delete, ctx, accSecret)
			mariaDBDatabaseName := mariadb.CreateMariaDBDatabase(namespace, heat.DatabaseCRName, mariadbv1.MariaDBDatabaseSpec{})
			mariaDBDatabase := mariadb.GetMariaDBDatabase(mariaDBDatabaseName)
			DeferCleanup(k8sClient.Delete, ctx, mariaDBDatabase)

			apiFixture := setupHeatKeystoneFixture(logger)
			DeferCleanup(apiFixture.Cleanup)
			keystoneAPIName := keystone.CreateKeystoneAPIWithFixture(namespace, apiFixture)
			keystone.UpdateKeystoneAPIEndpoint(keystoneAPIName, "internal", apiFixture.Endpoint())
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)

			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)

			infra.SimulateTransportURLReady(heatTransportURLName)
			mariadb.SimulateMariaDBAccountCompleted(heatDatabase)
			mariadb.SimulateMariaDBDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})
			th.SimulateJobSuccess(heatDbSyncName)
			simulateHeatKeystoneReady(heatName)
		})

		It("should wrap all service commands with dumb-init", func() {
			for _, service := range []struct {
				name string
				args []string
			}{
				{"heat-api", []string{"--single-child", "--", "/usr/sbin/httpd", "-DFOREGROUND"}},
				{"heat-cfnapi", []string{"--single-child", "--", "/usr/sbin/httpd", "-DFOREGROUND"}},
				{"heat-engine", []string{"--single-child", "--", "/usr/bin/heat-engine", "--config-dir", "/etc/heat/heat.conf.d"}},
			} {
				Eventually(func(g Gomega) {
					deployment := th.GetDeployment(types.NamespacedName{Namespace: namespace, Name: service.name})
					g.Expect(deployment.Spec.Template.Spec.Containers).NotTo(BeEmpty())
					container := deployment.Spec.Template.Spec.Containers[0]
					g.Expect(container.Command).To(Equal([]string{"/usr/bin/dumb-init"}))
					g.Expect(container.Args).To(Equal(service.args))
				}, timeout, interval).Should(Succeed(), service.name)
			}
		})

		It("should add the consumer finalizer to the transport secret", func() {
			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      HeatMessageBusSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(heat.TransportConsumerFinalizer))
			}, timeout, interval).Should(Succeed())
		})

		It("should remove the consumer finalizer from transport secret on CR deletion", func() {
			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      HeatMessageBusSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(heat.TransportConsumerFinalizer))
			}, timeout, interval).Should(Succeed())

			th.DeleteInstance(GetHeat(heatName))

			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      HeatMessageBusSecretName,
				})
				g.Expect(secret.Finalizers).NotTo(
					ContainElement(heat.TransportConsumerFinalizer))
			}, timeout, interval).Should(Succeed())
		})

		It("should move the finalizer from the old to the new secret on transport rotation", func() {
			oldSecretName := HeatMessageBusSecretName
			newSecretName := "rabbitmq-secret-rotated"

			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      oldSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(heat.TransportConsumerFinalizer))
			}, timeout, interval).Should(Succeed())

			simulateHeatSubServicesReady(heatName)
			Eventually(func(g Gomega) {
				h := GetHeat(heatName)
				g.Expect(h.Status.Conditions.IsTrue(condition.ReadyCondition)).To(BeTrue())
				g.Expect(h.Status.TransportURLSecret).To(Equal(oldSecretName))
			}, timeout, interval).Should(Succeed())

			newSecret := th.CreateSecret(
				types.NamespacedName{
					Namespace: namespace,
					Name:      newSecretName,
				},
				map[string][]byte{
					"transport_url": []byte("rabbit://rotated-user:rotated-pass@rabbitmq/fake"),
				},
			)
			DeferCleanup(k8sClient.Delete, ctx, newSecret)

			Eventually(func(g Gomega) {
				transport := infra.GetTransportURL(heatTransportURLName)
				transport.Status.SecretName = newSecretName
				g.Expect(k8sClient.Status().Update(ctx, transport)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      newSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(heat.TransportConsumerFinalizer))
			}, timeout, interval).Should(Succeed())

			Consistently(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      oldSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(heat.TransportConsumerFinalizer))
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				for _, depName := range []string{"heat-api", "heat-cfnapi", "heat-engine"} {
					th.SimulateDeploymentReplicaReady(types.NamespacedName{
						Namespace: namespace,
						Name:      depName,
					})
				}
				simulateHeatSubCRReady(g, heatName)
				h := GetHeat(heatName)
				if h.Annotations == nil {
					h.Annotations = map[string]string{}
				}
				h.Annotations["test-reconcile-trigger"] = fmt.Sprintf("%d", time.Now().UnixNano())
				g.Expect(k8sClient.Update(ctx, h)).To(Succeed())
			}, 10*time.Second, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      oldSecretName,
				})
				g.Expect(secret.Finalizers).NotTo(
					ContainElement(heat.TransportConsumerFinalizer))
				h := GetHeat(heatName)
				g.Expect(h.Status.TransportURLSecret).To(Equal(newSecretName))
			}, 10*time.Second, interval).Should(Succeed())
		})

		It("should hold the finalizer until the last sub-CR is ready", func() {
			oldSecretName := HeatMessageBusSecretName
			newSecretName := "rabbitmq-secret-rotated"

			simulateHeatSubServicesReady(heatName)
			Eventually(func(g Gomega) {
				h := GetHeat(heatName)
				g.Expect(h.Status.Conditions.IsTrue(condition.ReadyCondition)).To(BeTrue())
			}, timeout, interval).Should(Succeed())

			newSecret := th.CreateSecret(
				types.NamespacedName{
					Namespace: namespace,
					Name:      newSecretName,
				},
				map[string][]byte{
					"transport_url": []byte("rabbit://rotated-user:rotated-pass@rabbitmq/fake"),
				},
			)
			DeferCleanup(k8sClient.Delete, ctx, newSecret)

			Eventually(func(g Gomega) {
				transport := infra.GetTransportURL(heatTransportURLName)
				transport.Status.SecretName = newSecretName
				g.Expect(k8sClient.Status().Update(ctx, transport)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      newSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(heat.TransportConsumerFinalizer))
			}, timeout, interval).Should(Succeed())

			// Simulate only HeatAPI and HeatCfnAPI ready, but NOT HeatEngine.
			Eventually(func(g Gomega) {
				th.SimulateDeploymentReplicaReady(types.NamespacedName{
					Namespace: namespace,
					Name:      "heat-api",
				})
				th.SimulateDeploymentReplicaReady(types.NamespacedName{
					Namespace: namespace,
					Name:      "heat-cfnapi",
				})

				heatAPI := &heatv1.HeatAPI{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{
					Namespace: namespace,
					Name:      heatName.Name + "-api",
				}, heatAPI)).To(Succeed())
				heatAPI.Status.ObservedGeneration = heatAPI.Generation
				heatAPI.Status.ReadyCount = 1
				heatAPI.Status.Conditions.MarkTrue(condition.ReadyCondition, condition.ReadyMessage)
				g.Expect(k8sClient.Status().Update(ctx, heatAPI)).To(Succeed())

				heatCfnAPI := &heatv1.HeatCfnAPI{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{
					Namespace: namespace,
					Name:      heatName.Name + "-cfnapi",
				}, heatCfnAPI)).To(Succeed())
				heatCfnAPI.Status.ObservedGeneration = heatCfnAPI.Generation
				heatCfnAPI.Status.ReadyCount = 1
				heatCfnAPI.Status.Conditions.MarkTrue(condition.ReadyCondition, condition.ReadyMessage)
				g.Expect(k8sClient.Status().Update(ctx, heatCfnAPI)).To(Succeed())

				h := GetHeat(heatName)
				if h.Annotations == nil {
					h.Annotations = map[string]string{}
				}
				h.Annotations["test-reconcile-trigger"] = fmt.Sprintf("%d", time.Now().UnixNano())
				g.Expect(k8sClient.Update(ctx, h)).To(Succeed())
			}, 10*time.Second, interval).Should(Succeed())

			// The old secret's finalizer MUST be held (HeatEngine not ready)
			Consistently(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      oldSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(heat.TransportConsumerFinalizer))
			}, timeout, interval).Should(Succeed())

			// Now simulate all sub-CRs ready including HeatEngine
			Eventually(func(g Gomega) {
				for _, depName := range []string{"heat-api", "heat-cfnapi", "heat-engine"} {
					th.SimulateDeploymentReplicaReady(types.NamespacedName{
						Namespace: namespace,
						Name:      depName,
					})
				}
				simulateHeatSubCRReady(g, heatName)
				h := GetHeat(heatName)
				if h.Annotations == nil {
					h.Annotations = map[string]string{}
				}
				h.Annotations["test-reconcile-trigger"] = fmt.Sprintf("%d", time.Now().UnixNano())
				g.Expect(k8sClient.Update(ctx, h)).To(Succeed())
			}, 10*time.Second, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      oldSecretName,
				})
				g.Expect(secret.Finalizers).NotTo(
					ContainElement(heat.TransportConsumerFinalizer))
			}, 10*time.Second, interval).Should(Succeed())
		})
	})

	When("ApplicationCredential consumer finalizer is managed", func() {
		var (
			acSecretName          string
			servicePasswordSecret string
			keystoneAPIName       types.NamespacedName
		)

		BeforeEach(func() {
			servicePasswordSecret = "ac-test-osp-secret" //nolint:gosec // G101

			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatMessageBusSecret(namespace, HeatMessageBusSecretName))
			DeferCleanup(
				k8sClient.Delete, ctx, CreateHeatSecret(namespace, servicePasswordSecret))

			acSecretName = "ac-heat-a1b2c-secret" //nolint:gosec // G101
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: namespace,
					Name:      acSecretName,
				},
				Data: map[string][]byte{
					keystonev1.ACIDSecretKey:     []byte("a1b2ctest-ac-id"),
					keystonev1.ACSecretSecretKey: []byte("test-ac-secret"),
				},
			}
			DeferCleanup(k8sClient.Delete, ctx, secret)
			Expect(k8sClient.Create(ctx, secret)).To(Succeed())

			apiFixture := setupHeatKeystoneFixture(logger)
			DeferCleanup(apiFixture.Cleanup)
			keystoneAPIName = keystone.CreateKeystoneAPIWithFixture(namespace, apiFixture)
			keystone.UpdateKeystoneAPIEndpoint(keystoneAPIName, "internal", apiFixture.Endpoint())
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)

			spec := GetDefaultHeatSpec()
			spec["secret"] = servicePasswordSecret
			spec["auth"] = map[string]interface{}{
				"applicationCredentialSecret": acSecretName,
			}

			heatDatabase := types.NamespacedName{
				Namespace: namespace,
				Name:      heat.ServiceName,
			}
			acc, accSecret := mariadb.CreateMariaDBAccountAndSecret(heatDatabase, mariadbv1.MariaDBAccountSpec{})
			DeferCleanup(k8sClient.Delete, ctx, acc)
			DeferCleanup(k8sClient.Delete, ctx, accSecret)
			mariaDBDatabaseName := mariadb.CreateMariaDBDatabase(namespace, heat.DatabaseCRName, mariadbv1.MariaDBDatabaseSpec{})
			mariaDBDatabase := mariadb.GetMariaDBDatabase(mariaDBDatabaseName)
			DeferCleanup(k8sClient.Delete, ctx, mariaDBDatabase)

			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, "memcached", memcachedSpec))
			infra.SimulateMemcachedReady(memcachedName)
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					namespace,
					"openstack",
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)

			DeferCleanup(th.DeleteInstance, CreateHeat(heatName, spec))

			infra.SimulateTransportURLReady(heatTransportURLName)
			mariadb.SimulateMariaDBAccountCompleted(heatDatabase)
			mariadb.SimulateMariaDBDatabaseCompleted(types.NamespacedName{Namespace: namespace, Name: heat.DatabaseCRName})
			th.SimulateJobSuccess(heatDbSyncName)
		})

		It("should add the consumer finalizer to the AC secret", func() {
			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      acSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(heat.ACConsumerFinalizer))
			}, timeout, interval).Should(Succeed())
		})

		It("should track the consumed AC secret in status", func() {
			Eventually(func(g Gomega) {
				h := GetHeat(heatName)
				g.Expect(h.Status.ApplicationCredentialSecret).To(Equal(acSecretName))
			}, timeout, interval).Should(Succeed())
		})

		It("should move the finalizer from the old to the new secret on rotation", func() {
			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      acSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(heat.ACConsumerFinalizer))
			}, timeout, interval).Should(Succeed())

			simulateHeatSubServicesReady(heatName)
			Eventually(func(g Gomega) {
				h := GetHeat(heatName)
				g.Expect(h.Status.Conditions.IsTrue(condition.ReadyCondition)).To(BeTrue())
			}, timeout, interval).Should(Succeed())

			newACSecretName := "ac-heat-x9y8z-secret" //nolint:gosec // G101
			newSecret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: namespace,
					Name:      newACSecretName,
				},
				Data: map[string][]byte{
					keystonev1.ACIDSecretKey:     []byte("x9y8zrotated-ac-id"),
					keystonev1.ACSecretSecretKey: []byte("rotated-ac-secret"),
				},
			}
			DeferCleanup(k8sClient.Delete, ctx, newSecret)
			Expect(k8sClient.Create(ctx, newSecret)).To(Succeed())

			Eventually(func(g Gomega) {
				h := GetHeat(heatName)
				h.Spec.Auth.ApplicationCredentialSecret = newACSecretName
				g.Expect(k8sClient.Update(ctx, h)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      newACSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(heat.ACConsumerFinalizer))
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				for _, depName := range []string{"heat-api", "heat-cfnapi", "heat-engine"} {
					th.SimulateDeploymentReplicaReady(types.NamespacedName{
						Namespace: namespace,
						Name:      depName,
					})
				}
				simulateHeatSubCRReady(g, heatName)
				h := GetHeat(heatName)
				if h.Annotations == nil {
					h.Annotations = map[string]string{}
				}
				h.Annotations["test-reconcile-trigger"] = fmt.Sprintf("%d", time.Now().UnixNano())
				g.Expect(k8sClient.Update(ctx, h)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      acSecretName,
				})
				g.Expect(secret.Finalizers).NotTo(
					ContainElement(heat.ACConsumerFinalizer))
			}, 10*time.Second, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				h := GetHeat(heatName)
				g.Expect(h.Status.ApplicationCredentialSecret).To(Equal(newACSecretName))
			}, timeout, interval).Should(Succeed())
		})

		It("should remove the consumer finalizer from AC secret on CR deletion", func() {
			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      acSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(heat.ACConsumerFinalizer))
			}, timeout, interval).Should(Succeed())

			th.DeleteInstance(GetHeat(heatName))

			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: namespace,
					Name:      acSecretName,
				})
				g.Expect(secret.Finalizers).NotTo(
					ContainElement(heat.ACConsumerFinalizer))
			}, timeout, interval).Should(Succeed())
		})
	})
})
