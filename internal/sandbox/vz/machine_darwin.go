//go:build darwin && cgo

package vz

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	vzf "github.com/Code-Hex/vz/v4"
)

// machine is a VM of Apple's Virtualization framework. Its only devices
// are the ones configured here: virtio block devices, one virtio console,
// an entropy source and, with network access, one vsock device. No
// network, no shared directories, no graphics, no USB.
type machine struct {
	vm      *vzf.VirtualMachine
	console *os.File // the read end of the console pipe
	serial  *vzf.FileHandleSerialPortAttachment
	done    chan struct{}

	mu  sync.Mutex
	err error
}

func newMachine(mc MachineConfig) (Machine, error) {
	boot, err := vzf.NewLinuxBootLoader(mc.Kernel, vzf.WithCommandLine(mc.CmdLine))
	if err != nil {
		return nil, err
	}
	cfg, err := vzf.NewVirtualMachineConfiguration(boot, uint(mc.CPUs), uint64(mc.MemoryMiB)<<20) //nolint:gosec // validated sizes
	if err != nil {
		return nil, err
	}
	platform, err := vzf.NewGenericPlatformConfiguration()
	if err != nil {
		return nil, err
	}
	cfg.SetPlatformVirtualMachineConfiguration(platform)

	var disks []vzf.StorageDeviceConfiguration
	for _, d := range mc.Disks {
		// Writes reach the file before the VM counts as stopped: the
		// runner reads the results disk right after.
		att, err := vzf.NewDiskImageStorageDeviceAttachmentWithCacheAndSync(d.Path, d.ReadOnly,
			vzf.DiskImageCachingModeAutomatic, vzf.DiskImageSynchronizationModeFull)
		if err != nil {
			return nil, fmt.Errorf("disk %s: %w", d.Path, err)
		}
		dev, err := vzf.NewVirtioBlockDeviceConfiguration(att)
		if err != nil {
			return nil, err
		}
		disks = append(disks, dev)
	}
	cfg.SetStorageDevicesVirtualMachineConfiguration(disks)

	// The console: the guest writes into a pipe the provider reads; it
	// reads from /dev/null (nobody types into a sandbox).
	null, err := os.Open(os.DevNull)
	if err != nil {
		return nil, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		_ = null.Close()
		return nil, err
	}
	att, err := vzf.NewFileHandleSerialPortAttachment(null, w)
	if err != nil {
		_ = errors.Join(null.Close(), r.Close(), w.Close())
		return nil, err
	}
	serial, err := vzf.NewVirtioConsoleDeviceSerialPortConfiguration(att)
	if err != nil {
		_ = errors.Join(null.Close(), r.Close(), w.Close())
		return nil, err
	}
	cfg.SetSerialPortsVirtualMachineConfiguration([]*vzf.VirtioConsoleDeviceSerialPortConfiguration{serial})

	entropy, err := vzf.NewVirtioEntropyDeviceConfiguration()
	if err != nil {
		_ = errors.Join(null.Close(), r.Close(), w.Close())
		return nil, err
	}
	cfg.SetEntropyDevicesVirtualMachineConfiguration([]*vzf.VirtioEntropyDeviceConfiguration{entropy})
	if mc.Vsock {
		sock, err := vzf.NewVirtioSocketDeviceConfiguration()
		if err != nil {
			_ = errors.Join(null.Close(), r.Close(), w.Close())
			return nil, err
		}
		cfg.SetSocketDevicesVirtualMachineConfiguration([]vzf.SocketDeviceConfiguration{sock})
	}
	if ok, err := cfg.Validate(); !ok || err != nil {
		_ = errors.Join(null.Close(), r.Close(), w.Close())
		return nil, fmt.Errorf("invalid VM configuration: %w", err)
	}
	vm, err := vzf.NewVirtualMachine(cfg)
	if err != nil {
		_ = errors.Join(null.Close(), r.Close(), w.Close())
		return nil, err
	}
	// Subscribed before anybody can start the VM: past states are not
	// replayed, and one that finds the channel full is dropped. A VM goes
	// through a handful of states in its life, and watch reads all along.
	states := make(chan vzf.VirtualMachineState, 16)
	unsubscribe, err := vm.StateChangedNotify(states)
	if err != nil {
		_ = errors.Join(att.Close(), null.Close(), r.Close(), w.Close())
		return nil, err
	}
	m := &machine{vm: vm, console: r, serial: att, done: make(chan struct{})}
	// The framework holds its own references to the console's file
	// handles; ours can go once it has them.
	_ = null.Close()
	_ = w.Close()
	consoleDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(mc.Console, r)
		close(consoleDone)
	}()
	go m.watch(states, unsubscribe, consoleDone)
	return m, nil
}

// watch closes done once the VM has stopped (or failed) and its console
// output is read.
func (m *machine) watch(states <-chan vzf.VirtualMachineState, unsubscribe func(), consoleDone <-chan struct{}) {
	defer close(m.done)
loop:
	for state := range states {
		switch state {
		case vzf.VirtualMachineStateStopped:
			break loop
		case vzf.VirtualMachineStateError:
			m.setErr(errors.New("the VM stopped with an error"))
			break loop
		}
	}
	unsubscribe()
	m.closeSerial()
	// With the writing end closed, the copy reads what is left and ends by
	// itself. Closing our end is for the case that it does not: a console
	// must never hold up the end of a run.
	select {
	case <-consoleDone:
	case <-time.After(consoleDrain):
	}
	_ = m.console.Close()
	<-consoleDone
}

// consoleDrain is how long the rest of a stopped VM's console may take.
const consoleDrain = 2 * time.Second

// closeSerial closes the framework's copies of the console's files, which
// would otherwise stay open for every VM that ever ran. It refuses while a
// start or a stop is still settling, so it is asked again for a moment.
func (m *machine) closeSerial() {
	for range 20 {
		if err := m.serial.Close(); !errors.Is(err, vzf.ErrSerialPortAttachmentInUse) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (m *machine) setErr(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = err
}

func (m *machine) Start() error { return m.vm.Start() }

func (m *machine) Done() <-chan struct{} { return m.done }

func (m *machine) Err() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.err
}

func (m *machine) Stop() error {
	if !m.vm.CanStop() {
		return nil // already stopped or stopping
	}
	return m.vm.Stop()
}

func (m *machine) Listen(port uint32) (net.Listener, error) {
	devs := m.vm.SocketDevices()
	if len(devs) != 1 {
		return nil, errors.New("the VM has no vsock device")
	}
	return devs[0].Listen(port)
}
