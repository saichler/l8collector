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
package tests

import (
	"fmt"
	"testing"
	"time"

	"github.com/saichler/l8collector/go/collector/common"
	"github.com/saichler/l8collector/go/collector/service"
	"github.com/saichler/l8collector/go/tests/utils_collector"
	"github.com/saichler/l8pollaris/go/pollaris"
	targets2 "github.com/saichler/l8pollaris/go/pollaris/targets"
	"github.com/saichler/l8pollaris/go/types/l8tpollaris"
	"github.com/saichler/l8types/go/ifs"
	common2 "github.com/saichler/probler/go/prob/common"
)

const (
	// Its own name and area, so the other tests do not send to this collector.
	assignService = "CollAsgn"
	assignArea    = byte(50)
	assignLinks   = common2.GPU_Links_ID
	// Results reach the parser within the collector's 5 seconds aggregation.
	aggregation = time.Second * 6
	// Longer than the 1 second cadence plus a poll that is in progress.
	quiet = time.Second * 3
)

// assignPolls has one job that is sent once per start (ipAddress, so counting it
// counts the starts), and one that polls the device every second. It is named
// after the links ID, so only the targets of this test run it.
func assignPolls() *l8tpollaris.L8Pollaris {
	poll := func(name, what string, cadence int64) *l8tpollaris.L8Poll {
		return &l8tpollaris.L8Poll{Name: name, What: what, Protocol: l8tpollaris.L8PProtocol_L8PRESTAPI,
			Cadence: &l8tpollaris.L8PCadencePlan{Enabled: true, Cadences: []int64{cadence}}}
	}
	return &l8tpollaris.L8Pollaris{Name: assignLinks, Groups: []string{common.BOOT_STAGE_00},
		Polling: map[string]*l8tpollaris.L8Poll{
			"ipAddress": poll("ipAddress", "ipaddress", 3600),
			"device":    poll("device", "GET::/::", 1),
		}}
}

type assignEnv struct {
	t         *testing.T
	client    ifs.IVNic
	collector string
	recorder  *utils_collector.JobRecorder
}

func (this *assignEnv) post(message interface{}) {
	this.t.Helper()
	if err := this.client.Unicast(this.collector, assignService, assignArea, ifs.POST, message); err != nil {
		this.t.Fatal(err)
	}
}

func (this *assignEnv) request(action ifs.Action, list *l8tpollaris.L8PTargetList) *l8tpollaris.L8PTargetList {
	this.t.Helper()
	resp := this.client.Request(this.collector, assignService, assignArea, action, list, 10)
	if resp.Error() != nil {
		this.t.Fatal(resp.Error())
	}
	result, ok := resp.Element().(*l8tpollaris.L8PTargetList)
	if !ok {
		this.t.Fatalf("expected a target list but got %T", resp.Element())
	}
	return result
}

// running waits until the collector reports exactly the expected devices of this
// scenario as running. The other scenarios have their own devices.
func (this *assignEnv) running(when string, expected state) {
	this.t.Helper()
	wrong := ""
	for deadline := time.Now().Add(time.Second * 5); time.Now().Before(deadline); time.Sleep(time.Millisecond * 100) {
		got := make(map[string]bool)
		for _, target := range this.request(ifs.GET, &l8tpollaris.L8PTargetList{}).List {
			got[target.TargetId] = true
		}
		wrong = ""
		for device, isRunning := range expected {
			if got[device.Target.TargetId] != isRunning {
				wrong += fmt.Sprintf(" %s running: %v", device.Target.TargetId, !isRunning)
			}
		}
		if wrong == "" {
			return
		}
	}
	this.t.Fatalf("%s:%s", when, wrong)
}

// polled checks which devices are being polled, over a few cadences.
func (this *assignEnv) polled(when string, expected state) {
	this.t.Helper()
	time.Sleep(quiet) // a poll that was in progress may end
	before := make(map[*utils_collector.FakeDevice]int)
	for device := range expected {
		before[device] = device.Polls()
	}
	time.Sleep(quiet)
	for device, isPolled := range expected {
		if polls := device.Polls() - before[device]; (polls > 0) != isPolled {
			this.t.Errorf("%s: %s was polled %d times, expected polling: %v", when, device.Target.TargetId, polls, isPolled)
		}
	}
}

func (this *assignEnv) count(when, jobName string, expected int, devices ...*utils_collector.FakeDevice) {
	this.t.Helper()
	for _, device := range devices {
		if count := this.recorder.Count(device.Target.TargetId, jobName); count != expected {
			this.t.Errorf("%s: %s has %d %s jobs, expected %d", when, device.Target.TargetId, count, jobName, expected)
		}
	}
}

func listOf(devices ...*utils_collector.FakeDevice) *l8tpollaris.L8PTargetList {
	list := &l8tpollaris.L8PTargetList{}
	for _, device := range devices {
		list.List = append(list.List, device.Target)
	}
	return list
}

func newAssignEnv(t *testing.T) *assignEnv {
	vnic := topo.VnicByVnetNum(3, 2)
	services := vnic.Resources().Services()
	parser, parserArea := targets2.Links.Parser(assignLinks)

	sla := ifs.NewServiceLevelAgreement(&pollaris.PollarisService{}, pollaris.ServiceName, pollaris.ServiceArea, true, nil)
	sla.SetInitItems([]interface{}{assignPolls()})
	services.Activate(sla, vnic)
	services.Activate(ifs.NewServiceLevelAgreement(&utils_collector.JobRecorder{}, parser, parserArea, false, nil), vnic)
	services.Activate(ifs.NewServiceLevelAgreement(&service.CollectorService{}, assignService, assignArea, true, nil), vnic)

	// The service manager creates its own instance of a service.
	recorder, ok := services.ServiceHandler(parser, parserArea)
	if !ok {
		t.Fatal("no parser service")
	}

	client := topo.VnicByVnetNum(1, 1)
	client.Resources().Registry().Register(&l8tpollaris.L8PTarget{})
	client.Resources().Registry().Register(&l8tpollaris.L8PTargetList{})
	time.Sleep(time.Second)
	return &assignEnv{t: t, client: client, collector: vnic.Resources().SysConfig().LocalUuid, recorder: recorder.(*utils_collector.JobRecorder)}
}

// newDevices creates the devices of one scenario.
func newDevices(t *testing.T, name string, count int) []*utils_collector.FakeDevice {
	devices := make([]*utils_collector.FakeDevice, count)
	for i := range devices {
		devices[i] = utils_collector.NewFakeDevice(fmt.Sprintf("%s-%d", name, i), assignLinks, time.Millisecond*400)
		t.Cleanup(devices[i].Close)
	}
	return devices
}

type state = map[*utils_collector.FakeDevice]bool

// TestTargetAssignment sends the messages of the Targets service to a collector
// over the vnets, and checks what the collector really polls. The scenarios run
// at the same time, each with its own devices.
func TestTargetAssignment(t *testing.T) {
	env := newAssignEnv(t)
	run := func(name string, scenario func(env *assignEnv)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scenario(&assignEnv{t: t, client: env.client, collector: env.collector, recorder: env.recorder})
		})
	}
	run("ListOnlyStarts", listOnlyStarts)
	run("ReleaseAndDown", releaseAndDown)
	run("QuickRestarts", quickRestarts)
}

func listOnlyStarts(env *assignEnv) {
	devices := newDevices(env.t, "list", 3)
	a, b, single := devices[0], devices[1], devices[2]
	all := state{a: true, b: true, single: true}
	env.running("before any list", state{a: false, b: false, single: false})

	// The same list again and again starts each target once.
	for i := 0; i < 5; i++ {
		env.post(listOf(a, b))
	}
	env.post(single.Target)
	env.post(single.Target)
	env.running("after repeated lists", all)

	// A short, an empty or a broken list stops nothing.
	env.post(listOf(a))
	env.post(&l8tpollaris.L8PTargetList{})
	broken := &l8tpollaris.L8PTarget{TargetId: "broken", State: l8tpollaris.L8PTargetState_Up,
		Hosts: map[string]*l8tpollaris.L8PHost{"key": {HostId: "another key"}}}
	env.post(&l8tpollaris.L8PTargetList{List: []*l8tpollaris.L8PTarget{broken, a.Target}})
	env.polled("after short lists", all)
	env.running("after short lists", all)
	env.count("after all the lists", "ipAddress", 1, a, b, single)
}

func releaseAndDown(env *assignEnv) {
	devices := newDevices(env.t, "stop", 3)
	kept, released, down := devices[0], devices[1], devices[2]
	env.post(listOf(kept, released, down))
	env.running("after the list", state{kept: true, released: true, down: true})
	time.Sleep(aggregation) // the first start of each is counted before it is stopped

	// A release stops only the named target, without a device down report. Down
	// stops the target and reports it. A target that is not Up is not started.
	env.request(ifs.DELETE, &l8tpollaris.L8PTargetList{List: []*l8tpollaris.L8PTarget{{TargetId: released.Target.TargetId}}})
	down.Target.State = l8tpollaris.L8PTargetState_Down
	env.post(down.Target)
	env.post(listOf(down))
	env.polled("after the stops", state{kept: true, released: false, down: false})
	env.running("after the stops", state{kept: true, released: false, down: false})
	env.count("not down", "deviceStatus", 0, kept, released)
	env.count("down", "deviceStatus", 1, down)

	// Stopped targets start again with the next list, and the others do not.
	down.Target.State = l8tpollaris.L8PTargetState_Up
	env.post(listOf(kept, released, down))
	env.running("after the next list", state{kept: true, released: true, down: true})
	time.Sleep(aggregation)
	env.count("started again", "ipAddress", 2, released, down)
	env.count("never stopped", "ipAddress", 1, kept)
}

// quickRestarts stops and starts targets in the middle of polls. Run with -race.
func quickRestarts(env *assignEnv) {
	devices := newDevices(env.t, "quick", 3)
	a, b, c := devices[0], devices[1], devices[2]
	for i := 0; i < 20; i++ {
		env.post(listOf(a, b, c))
		time.Sleep(time.Millisecond * 50)
		env.request(ifs.DELETE, listOf(a, b, c))
	}
	env.polled("after the last release", state{a: false, b: false, c: false})
	env.post(listOf(a, b, c))
	env.polled("after the last list", state{a: true, b: true, c: true})
}
