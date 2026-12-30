package flaws

import (
	"strings"
	"testing"
)

func TestSum(t *testing.T) {
	s, err := Sum(strings.NewReader(`{"Metadata":{"OS":{"Family":"alpine","Name":"3.12","EOSL":true}},"Results":[{"Vulnerabilities":[
		{"VulnerabilityID":"A","PkgName":"x","InstalledVersion":"1","Severity":"LOW"},
		{"VulnerabilityID":"B","PkgName":"x","InstalledVersion":"1","Severity":"CRITICAL","PrimaryURL":"javascript:alert(1)"},
		{"VulnerabilityID":"C","PkgName":"y","InstalledVersion":"1","FixedVersion":"2","Severity":"CRITICAL","PrimaryURL":"https://exemple.test/c"},
		{"VulnerabilityID":"C","PkgName":"y","InstalledVersion":"1","FixedVersion":"2","Severity":"CRITICAL"},
		{"VulnerabilityID":"D","PkgName":"z","InstalledVersion":"1","Severity":"UNKNOWN"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !s.Known || !s.Ended || s.System != "alpine 3.12" || s.Critical != 2 || s.Low != 2 || s.Fixable != 1 || len(s.Flaws) != 4 {
		t.Errorf("%+v", s)
	}
	if s.Flaws[0].ID != "C" || s.Flaws[0].Link == "" || s.Flaws[1].Link != "" {
		t.Errorf("ordre ou liens : %+v", s.Flaws)
	}
	if s, err := Sum(strings.NewReader(`{}`)); err != nil || s.Known {
		t.Errorf("image vide : %+v %v", s, err)
	}
}
