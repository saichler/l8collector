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
package utils_collector

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/saichler/l8pollaris/go/types/l8tpollaris"
	"github.com/saichler/l8types/go/ifs"
)

// JobRecorder is a parser service that counts the jobs it receives per target,
// including all the jobs of an aggregated message.
type JobRecorder struct {
	MockParsingService
	jobs map[string]int
	lock sync.Mutex
}

// Activate implements the service interface.
func (this *JobRecorder) Activate(sla *ifs.ServiceLevelAgreement, vnic ifs.IVNic) error {
	this.jobs = make(map[string]int)
	return this.MockParsingService.Activate(sla, vnic)
}

// Post counts the jobs of the message.
func (this *JobRecorder) Post(pb ifs.IElements, vnic ifs.IVNic) ifs.IElements {
	this.lock.Lock()
	defer this.lock.Unlock()
	for _, elem := range pb.Elements() {
		if job, ok := elem.(*l8tpollaris.CJob); ok {
			this.jobs[job.TargetId+"/"+job.JobName]++
		}
	}
	return nil
}

// Count returns how many jobs with this name were received for the target.
func (this *JobRecorder) Count(targetId, jobName string) int {
	this.lock.Lock()
	defer this.lock.Unlock()
	return this.jobs[targetId+"/"+jobName]
}

// FakeDevice is an HTTPS device that answers slowly, so a stop often arrives in
// the middle of a poll, and counts its polls.
type FakeDevice struct {
	Target *l8tpollaris.L8PTarget
	server *httptest.Server
	polls  atomic.Int32
}

// NewFakeDevice starts a device and creates its target, in the Up state.
func NewFakeDevice(targetId, linksId string, delay time.Duration) *FakeDevice {
	device := &FakeDevice{}
	device.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		device.polls.Add(1)
		time.Sleep(delay)
		w.Write([]byte("{}"))
	}))
	addr, portName, _ := net.SplitHostPort(device.server.Listener.Addr().String())
	port, _ := strconv.Atoi(portName)
	config := &l8tpollaris.L8PHostProtocol{Protocol: l8tpollaris.L8PProtocol_L8PRESTAPI, Addr: addr,
		Port: int32(port), Ainfo: &l8tpollaris.AuthInfo{}}
	host := &l8tpollaris.L8PHost{HostId: targetId,
		Configs: map[int32]*l8tpollaris.L8PHostProtocol{int32(config.Protocol): config}}
	device.Target = &l8tpollaris.L8PTarget{TargetId: targetId, LinksId: linksId,
		State: l8tpollaris.L8PTargetState_Up, Hosts: map[string]*l8tpollaris.L8PHost{targetId: host}}
	return device
}

// Polls returns how many times the device was polled.
func (this *FakeDevice) Polls() int {
	return int(this.polls.Load())
}

// Close stops the device.
func (this *FakeDevice) Close() {
	this.server.Close()
}
