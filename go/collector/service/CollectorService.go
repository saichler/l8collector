/*
© 2025 Sharon Aicler (saichler@gmail.com)

Layer 8 Ecosystem is licensed under the Apache License, Version 2.0.
You may obtain a copy of the License at:

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package service provides the core collector service implementation that
// manages data collection from network devices. It handles service lifecycle,
// device target management, and coordinates host collectors for multi-protocol
// data collection.
package service

import (
	"fmt"
	"os"
	"sync"

	"github.com/saichler/l8collector/go/collector/protocols/k8sclient"
	"github.com/saichler/l8pollaris/go/pollaris/targets"
	"github.com/saichler/l8pollaris/go/types/l8tpollaris"
	"github.com/saichler/l8srlz/go/serialize/object"
	"github.com/saichler/l8types/go/ifs"
	"github.com/saichler/l8utils/go/utils/aggregator"
	"github.com/saichler/l8utils/go/utils/maps"
	"google.golang.org/protobuf/proto"
)

// CollectorService is the main service that manages data collection from
// network devices. It implements the Layer8 IService interface and coordinates
// multiple HostCollectors, one per target host.
//
// The service handles:
//   - Service activation and deactivation lifecycle
//   - Device target state changes (Up/Down)
//   - Host collector creation and management
//   - Protocol type registration
//
// The Targets service sends each collector one aggregated L8PTargetList with all
// its Up targets, periodically. See TargetAssignment.go for how it is handled.
//   - POST L8PTargetList: start the targets that are not running
//   - POST L8PTarget: start or stop one target, per its state
//   - DELETE L8PTargetList: release the named targets
//   - GET: report the targets that are running
type CollectorService struct {
	hostCollectors *maps.SyncMap // Map of hostId -> HostCollector
	mtx            sync.Mutex    // One start, stop, release or report at a time
	vnic           ifs.IVNic     // Virtual network interface for messaging
	agg            *aggregator.Aggregator
}

// Activate is the entry point for starting the CollectorService.
// It retrieves the collector configuration from the Links registry and
// activates the service with a Service Level Agreement (SLA).
//
// Parameters:
//   - linksID: The links identifier for looking up collector configuration
//   - vnic: The virtual network interface for service communication
func Activate(linksID string, vnic ifs.IVNic) {
	collServiceName, collServiceArea := targets.Links.Collector(linksID)
	vnic.Resources().Logger().Info("Starting Collector on ", collServiceName, " area ", collServiceArea)
	sla := ifs.NewServiceLevelAgreement(&CollectorService{}, collServiceName, collServiceArea, true, nil)
	vnic.Resources().Services().Activate(sla, vnic)
}

// Activate initializes the CollectorService when the service is activated.
// It sets up the host collectors map, registers required protobuf types,
// and activates the ExecuteService for handling remote job execution.
//
// Registered types:
//   - L8PTarget: Device target configuration
//   - L8PTargetList: Aggregated targets
//   - CMap: Map-based collection results
//   - CTable: Table-based collection results
//   - CJob: Collection job structure
//
// Returns:
//   - Always returns nil (activation cannot fail)
func (this *CollectorService) Activate(sla *ifs.ServiceLevelAgreement, vnic ifs.IVNic) error {
	this.hostCollectors = maps.NewSyncMap()
	this.vnic = vnic
	this.agg = aggregator.NewAggregator(vnic, 5, 0, 30)
	vnic.Resources().Registry().Register(&l8tpollaris.L8PTarget{})
	vnic.Resources().Registry().Register(&l8tpollaris.L8PTargetList{})
	vnic.Resources().Registry().Register(&l8tpollaris.CMap{})
	vnic.Resources().Registry().Register(&l8tpollaris.CTable{})
	vnic.Resources().Registry().Register(&l8tpollaris.CJob{})

	k8sclient.RegisterDeleteCallback(func(gvrText, namespace, name string) {
		this.handleK8sDelete(gvrText, namespace, name)
	})

	slaExec := ifs.NewServiceLevelAgreement(&ExecuteService{}, "exec", sla.ServiceArea(), false, nil)
	slaExec.SetArgs(this)
	vnic.Resources().Services().Activate(slaExec, vnic)

	return nil
}

func (this *CollectorService) handleK8sDelete(gvrText, namespace, name string) {
	linksId := k8sclient.GVRToLinksId(gvrText)
	if linksId == "" {
		return
	}

	cmap := &l8tpollaris.CMap{Data: map[string][]byte{
		"namespace": []byte(namespace),
		"name":      []byte(name),
	}}
	result, err := proto.Marshal(cmap)
	if err != nil {
		this.vnic.Resources().Logger().Error("handleK8sDelete marshal: ", err.Error())
		return
	}

	job := &l8tpollaris.CJob{
		LinksId: linksId,
		HostId:  os.Getenv("ClusterName"),
		Result:  result,
	}

	pService, pArea := targets.Links.Parser(linksId)
	fmt.Printf("[COLLECTOR-FWD-DELETE] gvr=%s linksId=%s ns=%s name=%s -> parser=(%s,%d)\n",
		gvrText, linksId, namespace, name, pService, pArea)
	this.agg.AddElement(job, ifs.Proximity, "", pService, pArea, ifs.DELETE)
}

// DeActivate is called when the service is being shut down.
// It releases the virtual network interface reference.
//
// Returns:
//   - Always returns nil
func (this *CollectorService) DeActivate() error {
	this.vnic = nil
	return nil
}

// Post handles an aggregated L8PTargetList, or a single L8PTarget. Starting is
// idempotent in both: a target that is already running is not started again.
//
// Parameters:
//   - pb: IElements containing the L8PTargetList or L8PTarget message
//   - vnic: The virtual network interface
//
// Returns:
//   - An empty response of the same type
func (this *CollectorService) Post(pb ifs.IElements, vnic ifs.IVNic) ifs.IElements {
	switch message := pb.Element().(type) {
	case *l8tpollaris.L8PTargetList:
		this.startTargets(message)
		return object.New(nil, &l8tpollaris.L8PTargetList{})
	case *l8tpollaris.L8PTarget:
		switch message.State {
		case l8tpollaris.L8PTargetState_Up:
			vnic.Resources().Logger().Info("Collector Service: Start polling device ", message.TargetId)
			this.startTarget(message)
		case l8tpollaris.L8PTargetState_Down:
			vnic.Resources().Logger().Info("Collector Service: Stop polling device ", message.TargetId)
			this.stopTarget(message)
		}
		return object.New(nil, &l8tpollaris.L8PTarget{})
	}
	return object.NewError(fmt.Sprintf("Collector Service: cannot post a %T", pb.Element()))
}

// Put is not implemented for CollectorService.
func (this *CollectorService) Put(pb ifs.IElements, vnic ifs.IVNic) ifs.IElements {
	return nil
}

// Patch is not implemented for CollectorService.
func (this *CollectorService) Patch(pb ifs.IElements, vnic ifs.IVNic) ifs.IElements {
	return nil
}

// Delete releases the targets named in an L8PTargetList: it stops polling them
// without reporting the devices as down. When it returns, no new poll starts; a
// poll that is already in progress may still end, and its result is dropped.
func (this *CollectorService) Delete(pb ifs.IElements, vnic ifs.IVNic) ifs.IElements {
	list, ok := pb.Element().(*l8tpollaris.L8PTargetList)
	if !ok {
		return object.NewError(fmt.Sprintf("Collector Service: cannot release a %T", pb.Element()))
	}
	this.releaseTargets(list)
	return object.New(nil, &l8tpollaris.L8PTargetList{})
}

// Get returns an L8PTargetList with the IDs of the targets that are running.
func (this *CollectorService) Get(pb ifs.IElements, vnic ifs.IVNic) ifs.IElements {
	return object.New(nil, this.runningTargets())
}

// GetCopy is not implemented for CollectorService.
func (this *CollectorService) GetCopy(pb ifs.IElements, vnic ifs.IVNic) ifs.IElements {
	return nil
}

// Failed handles failed message delivery for CollectorService.
func (this *CollectorService) Failed(pb ifs.IElements, vnic ifs.IVNic, msg *ifs.Message) ifs.IElements {
	return nil
}

// TransactionConfig returns nil as CollectorService doesn't use transactions.
func (this *CollectorService) TransactionConfig() ifs.ITransactionConfig {
	return nil
}

// WebService returns nil as CollectorService doesn't expose a web interface.
func (this *CollectorService) WebService() ifs.IWebService {
	return nil
}
