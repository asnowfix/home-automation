package myhome

import (
	"context"
	"fmt"
)

type MethodHandler func(ctx context.Context, in any) (any, error)

type MethodSignature struct {
	NewParams func() any
	NewResult func() any
}

type Method struct {
	Name      Verb
	Signature MethodSignature
	ActionE   MethodHandler
}

func Methods(name Verb) (*Method, error) {
	m, exists := methods[name]
	if !exists {
		return nil, fmt.Errorf("unknown or unregistered method %s", name)
	}
	return m, nil
}

func RegisterMethodHandler(name Verb, mh MethodHandler) {
	s, exists := signatures[name]
	if !exists {
		panic(fmt.Errorf("unknown method %s", name))
	}
	methods[name] = &Method{
		Name:      name,
		Signature: s,
		ActionE:   mh,
	}
}

// UnregisterMethodHandler removes a verb's handler. It exists so tests that
// register a stub can leave the shared registry as they found it.
func UnregisterMethodHandler(name Verb) {
	delete(methods, name)
}

var methods map[Verb]*Method = make(map[Verb]*Method)

var signatures map[Verb]MethodSignature = map[Verb]MethodSignature{
	DevicesMatch: {
		NewParams: func() any {
			return ""
		},
		NewResult: func() any {
			return &[]DeviceSummary{}
		},
	},
	DeviceLookup: {
		NewParams: func() any {
			return ""
		},
		NewResult: func() any {
			return &[]DeviceSummary{}
		},
	},
	DeviceShow: {
		NewParams: func() any {
			return &DeviceShowParams{}
		},
		NewResult: func() any {
			return &Device{}
		},
	},
	DeviceForget: {
		NewParams: func() any {
			return ""
		},
		NewResult: func() any {
			return nil
		},
	},
	DeviceRefresh: {
		NewParams: func() any {
			return "" // device identifier (id/name/host/etc)
		},
		NewResult: func() any {
			return nil
		},
	},
	DeviceSetup: {
		NewParams: func() any {
			return &DeviceSetupParams{}
		},
		NewResult: func() any {
			return nil
		},
	},
	DeviceUpdate: {
		NewParams: func() any {
			return &Device{}
		},
		NewResult: func() any {
			return nil
		},
	},
	DeviceExport: {
		NewParams: func() any {
			return "" // name pattern, "*" for all devices
		},
		NewResult: func() any {
			return &[]*Device{}
		},
	},
	TemperatureGet: {
		NewParams: func() any {
			return &TemperatureGetParams{}
		},
		NewResult: func() any {
			return &TemperatureRoomConfig{}
		},
	},
	TemperatureSet: {
		NewParams: func() any {
			return &TemperatureSetParams{}
		},
		NewResult: func() any {
			return &TemperatureSetResult{}
		},
	},
	TemperatureList: {
		NewParams: func() any {
			return nil
		},
		NewResult: func() any {
			return &TemperatureRoomList{}
		},
	},
	TemperatureDelete: {
		NewParams: func() any {
			return &TemperatureDeleteParams{}
		},
		NewResult: func() any {
			return &TemperatureDeleteResult{}
		},
	},
	TemperatureGetSchedule: {
		NewParams: func() any {
			return &TemperatureGetScheduleParams{}
		},
		NewResult: func() any {
			return &TemperatureScheduleResult{}
		},
	},
	TemperatureGetWeekdayDefaults: {
		NewParams: func() any {
			return &TemperatureGetWeekdayDefaultsParams{}
		},
		NewResult: func() any {
			return &TemperatureWeekdayDefaults{}
		},
	},
	TemperatureSetWeekdayDefault: {
		NewParams: func() any {
			return &TemperatureSetWeekdayDefaultParams{}
		},
		NewResult: func() any {
			return &TemperatureSetWeekdayDefaultResult{}
		},
	},
	TemperatureGetKindSchedules: {
		NewParams: func() any {
			return &TemperatureGetKindSchedulesParams{}
		},
		NewResult: func() any {
			return &TemperatureKindScheduleList{}
		},
	},
	TemperatureSetKindSchedule: {
		NewParams: func() any {
			return &TemperatureSetKindScheduleParams{}
		},
		NewResult: func() any {
			return &TemperatureSetKindScheduleResult{}
		},
	},
	OccupancyGetStatus: {
		NewParams: func() any {
			return nil
		},
		NewResult: func() any {
			return &OccupancyStatusResult{}
		},
	},
	HeaterGetConfig: {
		NewParams: func() any {
			return &HeaterGetConfigParams{}
		},
		NewResult: func() any {
			return &HeaterGetConfigResult{}
		},
	},
	HeaterSetConfig: {
		NewParams: func() any {
			return &HeaterSetConfigParams{}
		},
		NewResult: func() any {
			return &HeaterSetConfigResult{}
		},
	},
	ThermometerList: {
		NewParams: func() any {
			return nil
		},
		NewResult: func() any {
			return &ThermometerListResult{}
		},
	},
	DoorList: {
		NewParams: func() any {
			return nil
		},
		NewResult: func() any {
			return &DoorListResult{}
		},
	},
	RoomList: {
		NewParams: func() any {
			return nil
		},
		NewResult: func() any {
			return &RoomListResult{}
		},
	},
	RoomCreate: {
		NewParams: func() any {
			return &RoomCreateParams{}
		},
		NewResult: func() any {
			return &RoomCreateResult{}
		},
	},
	RoomEdit: {
		NewParams: func() any {
			return &RoomEditParams{}
		},
		NewResult: func() any {
			return &RoomEditResult{}
		},
	},
	RoomDelete: {
		NewParams: func() any {
			return &RoomDeleteParams{}
		},
		NewResult: func() any {
			return &RoomDeleteResult{}
		},
	},
	RoomSetup: {
		NewParams: func() any {
			return &RoomSetupParams{}
		},
		NewResult: func() any {
			return &RoomSetupResult{}
		},
	},
	DeviceSetRoom: {
		NewParams: func() any {
			return &DeviceSetRoomParams{}
		},
		NewResult: func() any {
			return nil
		},
	},
	DeviceListByRoom: {
		NewParams: func() any {
			return &DeviceListByRoomParams{}
		},
		NewResult: func() any {
			return &DeviceListByRoomResult{}
		},
	},
	SwitchToggle: {
		NewParams: func() any {
			return &SwitchParams{}
		},
		NewResult: func() any {
			return &SwitchResult{}
		},
	},
	SwitchOn: {
		NewParams: func() any {
			return &SwitchParams{}
		},
		NewResult: func() any {
			return &SwitchResult{}
		},
	},
	SwitchOff: {
		NewParams: func() any {
			return &SwitchParams{}
		},
		NewResult: func() any {
			return &SwitchResult{}
		},
	},
	SwitchStatus: {
		NewParams: func() any {
			return &SwitchParams{}
		},
		NewResult: func() any {
			return &SwitchResult{}
		},
	},
	SwitchAll: {
		NewParams: func() any {
			return &SwitchAllParams{}
		},
		NewResult: func() any {
			return &SwitchAllResult{}
		},
	},
	EventList: {
		NewParams: func() any {
			return &EventListRequest{}
		},
		NewResult: func() any {
			return &EventListResponse{}
		},
	},
	PoolGetStatus: {
		NewParams: func() any {
			return nil
		},
		NewResult: func() any {
			return &PoolGetStatusResult{}
		},
	},
	PoolSnapshot: {
		NewParams: func() any {
			return nil
		},
		NewResult: func() any {
			return &PoolSnapshotResult{}
		},
	},
	SolarClaimersList: {
		NewParams: func() any {
			return nil
		},
		NewResult: func() any {
			return &SolarClaimersListResult{}
		},
	},
	FetchList: {
		NewParams: func() any {
			return nil
		},
		NewResult: func() any {
			return &FetchListResult{}
		},
	},
	FetchDelete: {
		NewParams: func() any {
			return &FetchDeleteParams{}
		},
		NewResult: func() any {
			return &FetchDeleteResult{}
		},
	},
	VacuumList: {
		NewParams: func() any {
			return nil
		},
		NewResult: func() any {
			return &VacuumListResult{}
		},
	},
	VacuumStatusGet: {
		NewParams: func() any {
			return &VacuumParams{}
		},
		NewResult: func() any {
			return &VacuumRobot{}
		},
	},
	VacuumCommand: {
		NewParams: func() any {
			return &VacuumCommandParams{}
		},
		NewResult: func() any {
			return &VacuumOKResult{}
		},
	},
	VacuumClean: {
		NewParams: func() any {
			return &VacuumCleanParams{}
		},
		NewResult: func() any {
			return &VacuumCleanResult{}
		},
	},
	VacuumRooms: {
		NewParams: func() any {
			return &VacuumParams{}
		},
		NewResult: func() any {
			return &VacuumRoomsResult{}
		},
	},
	VacuumRoomName: {
		NewParams: func() any {
			return &VacuumRoomNameParams{}
		},
		NewResult: func() any {
			return &VacuumOKResult{}
		},
	},
	VacuumRoomAssign: {
		NewParams: func() any {
			return &VacuumRoomAssignParams{}
		},
		NewResult: func() any {
			return &VacuumRoomAssignResult{}
		},
	},
	VacuumRoomsSync: {
		NewParams: func() any {
			return &VacuumParams{}
		},
		NewResult: func() any {
			return &VacuumRoomsSyncResult{}
		},
	},
	VacuumAgendaGet: {
		NewParams: func() any {
			return &VacuumParams{}
		},
		NewResult: func() any {
			return &VacuumAgendaResult{}
		},
	},
	VacuumAgendaSet: {
		NewParams: func() any {
			return &VacuumAgendaSetParams{}
		},
		NewResult: func() any {
			return &VacuumAgendaResult{}
		},
	},
	VacuumAgendaSkip: {
		NewParams: func() any {
			return &VacuumAgendaSkipParams{}
		},
		NewResult: func() any {
			return &VacuumAgendaResult{}
		},
	},
	VacuumAgendaEnable: {
		NewParams: func() any {
			return &VacuumAgendaEnableParams{}
		},
		NewResult: func() any {
			return &VacuumAgendaResult{}
		},
	},
	VacuumExport: {
		NewParams: func() any {
			return nil
		},
		NewResult: func() any {
			return &VacuumDump{}
		},
	},
	VacuumImport: {
		NewParams: func() any {
			return &VacuumDump{}
		},
		NewResult: func() any {
			return &VacuumImportResult{}
		},
	},
}
