package domain

// ServiceState is how real a company that Kiflet works through is, on a server.
type ServiceState string

// The states of a service.
const (
	Live ServiceState = "live"
	// Simulated is one that only pretends: it sends nothing and takes no money.
	Simulated ServiceState = "simulated"
	// Sandbox is one whose part the provider sandbox plays.
	Sandbox ServiceState = "sandbox"
)

// ServiceStates are all of them.
var ServiceStates = []ServiceState{Live, Simulated, Sandbox}

// The services, whose words the office reads (text.KindService). The texts and the email that
// wait are counted by the same codes.
const (
	SMS      = "sms"
	Email    = "email"
	Payments = "payments"
)

// Services are all of them.
var Services = []string{SMS, Email, Payments}

// LittleRoom says whether a disk is nearly full: less than a tenth of it is left, or a
// gibibyte.
func LittleRoom(free, total uint64) bool {
	const tenth, gibibyte = 10, 1 << 30
	return free < total/tenth || free < gibibyte
}
