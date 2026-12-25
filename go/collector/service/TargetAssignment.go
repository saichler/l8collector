/*
 * © 2025 Sharon Aicler (saichler@gmail.com)
 *
 * Layer 8 Ecosystem is licensed under the Apache License, Version 2.0.
 * You may obtain a copy of the License at:
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package service

import (
	"errors"
	"fmt"

	"github.com/saichler/l8pollaris/go/types/l8tpollaris"
	"github.com/saichler/l8utils/go/utils/strings"
)

// The reasons a target stops, as printed in the [COLLECTOR-STOP] line.
const (
	stopDown     = "down"
	stopReleased = "released"
)

// logEvent prints one line per target event. It does not use the logger, so the
// line is there whatever the log level is: the end-to-end tests read these
// lines to see which collector polls which target.
func logEvent(event, format string, args ...interface{}) {
	fmt.Println("[COLLECTOR-" + event + "] " + fmt.Sprintf(format, args...))
}

// startTargets starts the Up targets of an aggregated list that are not running
// yet. The Targets service sends the same list again and again, so a target that
// is already running is left alone. A list never stops anything: a target that
// is missing from it is not touched.
func (this *CollectorService) startTargets(list *l8tpollaris.L8PTargetList) {
	this.mtx.Lock()
	defer this.mtx.Unlock()
	logEvent("LIST", "targets=%d", len(list.List))
	for _, target := range list.List {
		if target == nil || target.State != l8tpollaris.L8PTargetState_Up {
			continue
		}
		this.logStartError(target, this.startPolling(target))
	}
}

// startTarget starts a single target, if it is not running yet.
func (this *CollectorService) startTarget(target *l8tpollaris.L8PTarget) {
	this.mtx.Lock()
	defer this.mtx.Unlock()
	this.logStartError(target, this.startPolling(target))
}

func (this *CollectorService) logStartError(target *l8tpollaris.L8PTarget, err error) {
	if err != nil {
		this.vnic.Resources().Logger().Error("Collector Service: Error starting polling device ",
			target.TargetId, ": ", err.Error())
	}
}

// startPolling starts a HostCollector for each host of the target that does not
// have one yet. A host that fails to start does not keep the others from
// starting, and is tried again on the next start message. The caller holds the lock.
func (this *CollectorService) startPolling(target *l8tpollaris.L8PTarget) error {
	var failed error
	for _, host := range target.Hosts {
		if host == nil {
			failed = errors.Join(failed, errors.New("target has an empty host"))
			continue
		}
		key := hostCollectorKey(target.TargetId, host.HostId)
		if this.hostCollectors.Contains(key) {
			continue
		}
		hc := newHostCollector(target, host.HostId, this)
		if err := hc.start(); err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		this.hostCollectors.Put(key, hc)
	}
	return failed
}

// stopTarget stops all the hosts of a target and reports the device as down.
func (this *CollectorService) stopTarget(target *l8tpollaris.L8PTarget) {
	this.mtx.Lock()
	defer this.mtx.Unlock()
	for _, host := range target.Hosts {
		if host != nil {
			this.stopHost(hostCollectorKey(target.TargetId, host.HostId), stopDown)
		}
	}
}

// releaseTargets stops exactly the targets named in the list, without reporting
// the devices as down: another collector is about to poll them.
func (this *CollectorService) releaseTargets(list *l8tpollaris.L8PTargetList) {
	this.mtx.Lock()
	defer this.mtx.Unlock()
	named := make(map[string]bool, len(list.List))
	for _, target := range list.List {
		if target != nil {
			named[target.TargetId] = true
		}
	}
	keys := make([]interface{}, 0)
	this.hostCollectors.Iterate(func(k, v interface{}) {
		if named[v.(*HostCollector).target.TargetId] {
			keys = append(keys, k)
		}
	})
	for _, key := range keys {
		this.stopHost(key, stopReleased)
	}
}

// stopHost stops one HostCollector and forgets it. The caller holds the lock.
func (this *CollectorService) stopHost(key interface{}, reason string) {
	h, ok := this.hostCollectors.Get(key)
	if !ok {
		return
	}
	this.hostCollectors.Delete(key)
	h.(*HostCollector).stop(reason)
}

// runningTargets returns the IDs of the targets this collector is running. It
// waits for a list that is being started, so the answer is never a partial one.
func (this *CollectorService) runningTargets() *l8tpollaris.L8PTargetList {
	this.mtx.Lock()
	defer this.mtx.Unlock()
	ids := make(map[string]bool)
	this.hostCollectors.Iterate(func(k, v interface{}) {
		ids[v.(*HostCollector).target.TargetId] = true
	})
	list := &l8tpollaris.L8PTargetList{List: make([]*l8tpollaris.L8PTarget, 0, len(ids))}
	for id := range ids {
		list.List = append(list.List, &l8tpollaris.L8PTarget{TargetId: id, State: l8tpollaris.L8PTargetState_Up})
	}
	return list
}

// hostCollectorKey generates a unique key for storing HostCollectors in the map.
// The key is a concatenation of the device ID and host ID.
func hostCollectorKey(deviceId, hostId string) string {
	return strings.New(deviceId, hostId).String()
}
