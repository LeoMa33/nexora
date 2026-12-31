package core

import "testing"

func TestTrialRefusal(t *testing.T) {
	web := Service{Image: "nginx:1.27", Mode: "replicated", Desired: 1, Orchestrator: KindSwarm}
	if why := TrialRefusal(web); why != "" {
		t.Fatalf("un site simple peut avoir deux versions : %s", why)
	}
	for name, change := range map[string]func(*Service){
		"base":    func(s *Service) { s.Image = "postgres:17" },
		"compose": func(s *Service) { s.Orchestrator = KindCompose },
		"arrêté":  func(s *Service) { s.Desired = 0 },
		"volume":  func(s *Service) { s.Mounts = []Mount{{Source: "data", Target: "/data"}} },
		"port":    func(s *Service) { s.Ports = []Port{{Published: 80, Mode: "host"}} },
	} {
		s := web
		change(&s)
		if TrialRefusal(s) == "" {
			t.Errorf("%s : deux versions ne doivent pas être proposées", name)
		}
	}
	web.Desired = 3
	web.Mounts = []Mount{{Source: "data", Target: "/data"}}
	if why := TrialRefusal(web); why != "" {
		t.Errorf("des répliques qui partagent déjà le volume l'acceptent : %s", why)
	}
}
