//go:build linux && interop

package integration

import "fmt"

// The fixture and expected recipients are independent of the APRSGo parser.
// Positions use two distant clusters and change station IDs every second
func mixedLine(source, round int) string {
	var body string
	switch {
	case source < 10:
		body = "!4903.50N/07201.75W>near"
	case source < 20:
		body = "!3746.00N/12225.00W>far"
	case source == 20:
		body = ">status"
	case source == 21:
		body = ":TARGET   :directed"
	case source == 22:
		body = ";LABTEST  *090902z4903.50N/07201.75W-Object"
	case source == 23:
		body = fmt.Sprintf("T#%03d,113,000,000,000,000,00000000", round%1000)
	}
	return fmt.Sprintf("SRC%02d%04d>APRS,qAR,TXGO-1:%s %09d\r\n", source, (round/10)%10000, body, round)
}

func sourceRange(from, to int) []int {
	result := make([]int, to-from)
	for i := range result {
		result[i] = from + i
	}
	return result
}

func mixedRecipients(i int) (string, []int) {
	switch i % 32 {
	case 0:
		return "p/SRC", sourceRange(0, soakSources)
	case 1:
		return "t/s", []int{20}
	case 2:
		return "t/m", []int{21}
	case 3:
		return "g/TARGET", []int{21}
	case 4:
		return "o/LABTEST", []int{22}
	case 5:
		return "r/49.05/-72/30", append(sourceRange(0, 10), 22)
	case 6:
		return "a/38/-123/37/-122", sourceRange(10, 20)
	case 7:
		return "t/t", []int{23}
	case 8:
		return "p/SRC0 -p/SRC00", sourceRange(1, 10)
	case 9:
		return "p/SRC1", sourceRange(10, 20)
	default:
		return fmt.Sprintf("p/SRC%02d", i%soakSources), []int{i % soakSources}
	}
}
