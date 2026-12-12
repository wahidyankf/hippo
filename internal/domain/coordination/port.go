package coordination

import (
	"fmt"
	"regexp"
)

// highestPort is the largest TCP port number.
const highestPort = 65535

var portOwnerPattern = regexp.MustCompile(`^[a-z0-9-]+$`)

// ValidatePortLeaseRequest checks the complete port range and safe owner name.
func ValidatePortLeaseRequest(port int, ownerName string, minimum, maximum int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("%w %d", errPortMustBeBetween1, highestPort)
	}
	if port < minimum || port > maximum {
		return fmt.Errorf("port %d %w %d and maximum %d", port, errMustBeBetweenTheLease, minimum, maximum)
	}
	if !portOwnerPattern.MatchString(ownerName) {
		return errPortLeaseOwnerIsInvalid
	}

	return nil
}
