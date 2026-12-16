package driver

import (
	"context"
	"errors"
	"strings"
	"testing"

	ipmi "github.com/bougou/go-ipmi"

	"github.com/horizon/orion/plugins/baremetal/bmc"
)

type fakeIPMIClient struct {
	status      *ipmi.GetChassisStatusResponse
	statusErr   error
	bootErr     error
	controlErr  error
	deviceID    *ipmi.GetDeviceIDResponse
	deviceIDErr error
	frus        []*ipmi.FRU
	frusErr     error
	closeErr    error

	controlAction  ipmi.ChassisControl
	controlCalled  bool
	bootSelector   ipmi.BootDeviceSelector
	bootType       ipmi.BIOSBootType
	bootPersistent bool
	bootCalled     bool
	closeCalled    bool
}

func (f *fakeIPMIClient) GetChassisStatus() (*ipmi.GetChassisStatusResponse, error) {
	return f.status, f.statusErr
}

func (f *fakeIPMIClient) SetBootDevice(selector ipmi.BootDeviceSelector, bootType ipmi.BIOSBootType, persist bool) error {
	f.bootCalled = true
	f.bootSelector = selector
	f.bootType = bootType
	f.bootPersistent = persist
	return f.bootErr
}

func (f *fakeIPMIClient) ChassisControl(control ipmi.ChassisControl) (*ipmi.ChassisControlResponse, error) {
	f.controlCalled = true
	f.controlAction = control
	if f.controlErr != nil {
		return nil, f.controlErr
	}
	return &ipmi.ChassisControlResponse{}, nil
}

func (f *fakeIPMIClient) GetDeviceID() (*ipmi.GetDeviceIDResponse, error) {
	return f.deviceID, f.deviceIDErr
}

func (f *fakeIPMIClient) GetFRUs() ([]*ipmi.FRU, error) {
	return f.frus, f.frusErr
}

func (f *fakeIPMIClient) Close() error {
	f.closeCalled = true
	return f.closeErr
}

func TestContextErr(t *testing.T) {
	if err := contextErr(context.Background()); err != nil {
		t.Fatalf("contextErr = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := contextErr(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("contextErr = %v", err)
	}
}

func TestMapIPMIBootDevice(t *testing.T) {
	cases := map[bmc.BootDevice]ipmi.BootDeviceSelector{
		bmc.BootDevicePxe:   ipmi.BootDeviceSelectorForcePXE,
		bmc.BootDeviceDisk:  ipmi.BootDeviceSelectorForceHardDrive,
		bmc.BootDeviceUsb:   ipmi.BootDeviceSelectorForceHardDrive,
		bmc.BootDeviceCdrom: ipmi.BootDeviceSelectorForceCDROM,
		bmc.BootDeviceBios:  ipmi.BootDeviceSelectorForceBIOSSetup,
		bmc.BootDeviceNone:  ipmi.BootDeviceSelectorNoOverride,
	}
	for device, want := range cases {
		got, ok := mapIPMIBootDevice(device)
		if !ok || got != want {
			t.Fatalf("mapIPMIBootDevice(%q) = %v, %v", device, got, ok)
		}
	}
	if _, ok := mapIPMIBootDevice("floppy"); ok {
		t.Fatal("expected unsupported device")
	}
}

func TestNewIPMIDriverRequiresAddress(t *testing.T) {
	if _, err := NewIPMIDriver(IPMIConfig{Address: " "}); err == nil ||
		!strings.Contains(err.Error(), "IPMI address is required") {
		t.Fatalf("err = %v", err)
	}
}

func TestIPMIDriverPowerControls(t *testing.T) {
	cases := []struct {
		name   string
		call   func(*ipmiDriver, context.Context) error
		action ipmi.ChassisControl
	}{
		{"power on", func(d *ipmiDriver, ctx context.Context) error { return d.PowerOn(ctx) }, ipmi.ChassisControlPowerUp},
		{"power off", func(d *ipmiDriver, ctx context.Context) error { return d.PowerOff(ctx) }, ipmi.ChassisControlPowerDown},
		{"reboot", func(d *ipmiDriver, ctx context.Context) error { return d.Reboot(ctx) }, ipmi.ChassisControlPowerCycle},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeIPMIClient{}
			d := &ipmiDriver{client: client}
			if err := tc.call(d, context.Background()); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if !client.controlCalled || client.controlAction != tc.action {
				t.Fatalf("chassis control = %v called=%v", client.controlAction, client.controlCalled)
			}
		})
	}
}

func TestIPMIDriverPowerControlError(t *testing.T) {
	client := &fakeIPMIClient{controlErr: errors.New("bmc down")}
	d := &ipmiDriver{client: client}
	err := d.PowerOn(context.Background())
	if err == nil || !strings.Contains(err.Error(), "failed to set IPMI power state: bmc down") {
		t.Fatalf("err = %v", err)
	}
}

func TestIPMIDriverGetPowerState(t *testing.T) {
	on := &ipmiDriver{client: &fakeIPMIClient{status: &ipmi.GetChassisStatusResponse{PowerIsOn: true}}}
	if state, err := on.GetPowerState(context.Background()); err != nil || state != bmc.PowerStateOn {
		t.Fatalf("state = %q, err = %v", state, err)
	}

	off := &ipmiDriver{client: &fakeIPMIClient{status: &ipmi.GetChassisStatusResponse{}}}
	if state, err := off.GetPowerState(context.Background()); err != nil || state != bmc.PowerStateOff {
		t.Fatalf("state = %q, err = %v", state, err)
	}

	failing := &ipmiDriver{client: &fakeIPMIClient{statusErr: errors.New("timeout")}}
	state, err := failing.GetPowerState(context.Background())
	if state != bmc.PowerStateUnknown || err == nil ||
		!strings.Contains(err.Error(), "failed to get chassis status: timeout") {
		t.Fatalf("state = %q, err = %v", state, err)
	}
}

func TestIPMIDriverSetBootDevice(t *testing.T) {
	client := &fakeIPMIClient{}
	d := &ipmiDriver{client: client}
	if err := d.SetBootDevice(context.Background(), bmc.BootDevicePxe, true); err != nil {
		t.Fatalf("SetBootDevice: %v", err)
	}
	if !client.bootCalled || client.bootSelector != ipmi.BootDeviceSelectorForcePXE {
		t.Fatalf("boot = %v called=%v", client.bootSelector, client.bootCalled)
	}
	if client.bootType != ipmi.BIOSBootTypeLegacy || !client.bootPersistent {
		t.Fatalf("boot type=%v persistent=%v", client.bootType, client.bootPersistent)
	}
}

func TestIPMIDriverSetBootDeviceUnsupported(t *testing.T) {
	client := &fakeIPMIClient{}
	d := &ipmiDriver{client: client}
	err := d.SetBootDevice(context.Background(), "floppy", false)
	if err == nil || !strings.Contains(err.Error(), `unsupported IPMI boot device "floppy"`) {
		t.Fatalf("err = %v", err)
	}
	if client.bootCalled {
		t.Fatal("client should not be called")
	}
}

func TestIPMIDriverSetBootDeviceError(t *testing.T) {
	client := &fakeIPMIClient{bootErr: errors.New("denied")}
	d := &ipmiDriver{client: client}
	err := d.SetBootDevice(context.Background(), bmc.BootDeviceDisk, false)
	if err == nil || !strings.Contains(err.Error(), "failed to set IPMI boot device: denied") {
		t.Fatalf("err = %v", err)
	}
}

func TestIPMIDriverGetInventory(t *testing.T) {
	notPresent := &ipmi.FRU{}
	notPresent.ProductInfoArea = nil
	client := &fakeIPMIClient{
		deviceID: &ipmi.GetDeviceIDResponse{MajorFirmwareRevision: 1, MinorFirmwareRevision: 5},
		frus: []*ipmi.FRU{
			nil,
			notPresent,
			{ProductInfoArea: &ipmi.FRUProductInfoArea{
				Manufacturer: []byte(" Acme Corp "),
				Name:         []byte(" PowerEdge "),
				SerialNumber: []byte(" SN-9 "),
			}},
		},
	}
	d := &ipmiDriver{client: client}
	inv, err := d.GetInventory(context.Background())
	if err != nil {
		t.Fatalf("GetInventory: %v", err)
	}
	if inv.FirmwareVersion != "1.05" {
		t.Fatalf("firmware = %q", inv.FirmwareVersion)
	}
	if inv.Manufacturer != "Acme Corp" || inv.Model != "PowerEdge" || inv.SerialNumber != "SN-9" {
		t.Fatalf("inventory = %+v", inv)
	}
}

func TestIPMIDriverGetInventoryToleratesFailures(t *testing.T) {
	client := &fakeIPMIClient{
		deviceIDErr: errors.New("no device id"),
		frusErr:     errors.New("no fru"),
	}
	d := &ipmiDriver{client: client}
	inv, err := d.GetInventory(context.Background())
	if err != nil {
		t.Fatalf("GetInventory: %v", err)
	}
	if inv == nil || inv.Manufacturer != "" || inv.FirmwareVersion != "" {
		t.Fatalf("inventory = %+v", inv)
	}
}

func TestIPMIDriverClose(t *testing.T) {
	client := &fakeIPMIClient{}
	d := &ipmiDriver{client: client}
	if err := d.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !client.closeCalled {
		t.Fatal("client not closed")
	}

	failing := &ipmiDriver{client: &fakeIPMIClient{closeErr: errors.New("gone")}}
	if err := failing.Close(context.Background()); err == nil {
		t.Fatal("expected close error")
	}

	nilClient := &ipmiDriver{}
	if err := nilClient.Close(context.Background()); err != nil {
		t.Fatalf("nil client Close: %v", err)
	}
}

func TestIPMIDriverHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	client := &fakeIPMIClient{}
	d := &ipmiDriver{client: client}

	if err := d.PowerOn(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("PowerOn err = %v", err)
	}
	if err := d.PowerOff(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("PowerOff err = %v", err)
	}
	if err := d.Reboot(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Reboot err = %v", err)
	}
	if _, err := d.GetPowerState(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("GetPowerState err = %v", err)
	}
	if err := d.SetBootDevice(ctx, bmc.BootDevicePxe, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("SetBootDevice err = %v", err)
	}
	if _, err := d.GetInventory(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("GetInventory err = %v", err)
	}
	if err := d.Close(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Close err = %v", err)
	}

	if client.controlCalled || client.bootCalled || client.closeCalled {
		t.Fatal("client should not be called with a canceled context")
	}
}
