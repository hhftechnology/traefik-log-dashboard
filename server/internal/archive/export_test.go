package archive

// SetForTest puts set in effect without its bounds, so a test can use a
// budget far below MinBytes. Nothing is stored.
func (s *Service) SetForTest(set Settings) { s.cur.Store(&set) }
