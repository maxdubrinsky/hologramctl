package main

// policy is the human review of every operation in the spec: what it does to
// the account, and whether it spends money or exposes the API key.
//
// It is deliberately exhaustive. The spec says what an endpoint takes, not
// whether running it is safe to hand to a model, so each new operation needs a
// person to decide. gen-catalog refuses to write a catalogue while any
// operation is missing from this table, which is what turns a spec drift PR red
// until someone has looked at it. Entries for operations that no longer exist
// fail the same way, so the table cannot rot.
//
// Billable is conservative: anything that activates a SIM, changes its plan,
// resumes it (which restarts its monthly charge), or sends traffic that is
// metered (SMS, cloud messages) counts. Where the risk depends on a parameter
// value, the base entry is the least risky case and values escalates it.
type rule struct {
	kind      string
	billable  bool
	sensitive bool
	// values escalates the classification for particular parameter values,
	// for operations whose risk depends on what you ask for.
	values []valueRule
}

type valueRule struct {
	param, value string
	kind         string
	billable     bool
}

var (
	read        = rule{kind: "read"}
	write       = rule{kind: "write"}
	destructive = rule{kind: "destructive"}
	billable    = rule{kind: "write", billable: true}

	// SIM state changes: pausing is a reversible write and the thing an
	// operator most wants an agent able to do; resuming restarts billing;
	// deactivating cannot be undone.
	// Only the values named here are trusted; any other value is treated as
	// the most severe one.
	stateChange = rule{kind: "write", values: []valueRule{
		{param: "state", value: "pause", kind: "write"},
		{param: "state", value: "live", kind: "write", billable: true},
		{param: "state", value: "deactivate", kind: "destructive", billable: true},
	}}
)

var policy = map[string]rule{
	// Async change requests
	"listAsyncChangeRequests": read,
	"getAsyncChangeRequest":   read,

	// Events (CSR data)
	"listCsrData":     read,
	"getCsrDataEntry": read,
	"listCsrTags":     read,

	// SIMs
	"getDevices":                 read,
	"getDevicePages":             read,
	"getDeviceCount":             read,
	"getPastActiveDeviceCount":   read,
	"getDevice":                  read,
	"getDeviceNames":             read,
	"getDeviceLocations":         read,
	"getDevicesWithOpenSessions": read,
	"getDeviceWebhook":           read,
	"getDeviceBatchStateJobs":    read,
	"getDevicesReport":           read,
	"updateDevice":               write,
	"updateDeviceNames":          write,
	"updateSimLocation":          write,
	// Moving SIMs to another organisation can hand them to an org the caller
	// cannot see back into.
	"transferDevicesToOrganization": destructive,
	"changeDeviceStateSingle":       stateChange,
	"changeDeviceStateBulk":         stateChange,
	"createDeviceChangeStateTasks":  stateChange,
	"changeDeviceUsageLimitSingle":  write,
	"changeDeviceUsageLimitBulk":    write,
	"createDeviceUsageLimitTasks":   write,
	"changeDevicePlanSingle":        billable,
	"changeDevicePlanBulk":          billable,
	"bulkClaimCellularLinks":        billable,

	// Tags
	"getDeviceTags":       read,
	"addDeviceTag":        write,
	"updateDeviceTagName": write,
	"linkDeviceTag":       write,
	"unlinkDeviceTag":     write,
	"deleteDeviceTag":     destructive,

	// Messaging
	"postDeviceMessage": billable,
	"sendOutboundSMS":   billable,
	"receiveInboundSMS": billable,

	// SIM configuration (Conductor)
	"listSimConfigurations":  read,
	"getSimConfiguration":    read,
	"configureSimCards":      write,
	"configureSingleSimCard": write,

	// Tunnel keys
	"listTunnelKeys":   read,
	"createTunnelKey":  write,
	"disableTunnelKey": write,
	"enableTunnelKey":  write,

	// Usage
	"getRecentUsage":                   read,
	"getDailyUsage":                    read,
	"getMonthlyUsage":                  read,
	"getLastPeriodWithUsage":           read,
	"getBillingUsage":                  read,
	"getTotalUsage":                    read,
	"getSMSUsage":                      read,
	"getSIMsCurrentBillingPeriodUsage": read,

	// Organisations, users and billing
	"listOrganizations":          read,
	"createOrganization":         write,
	"getOrganization":            read,
	"getOrganizationBilling":     read,
	"listPendingInvites":         read,
	"listBillingStatements":      read,
	"getBillingStatementCsv":     read,
	"getBalanceDataForOrg":       read,
	"getBalanceHistoryForOrg":    read,
	"getOrganizationDevicePlans": read,
	"listUsers":                  read,
	"getUser":                    read,
	"updateUser":                 write,

	// Plans
	"getPlans":       read,
	"getPlan":        read,
	"getPlanPricing": read,

	// Personal account
	"getCurrentUser":                read,
	"confirmCurrentUserEmailChange": write,
	// The API key is the credential this tool runs on. Reading it would put
	// it in a model's context; generating a new one revokes the old one and
	// locks this tool out.
	"getAPIKey":      {kind: "read", sensitive: true},
	"generateAPIKey": {kind: "destructive", sensitive: true},
}
