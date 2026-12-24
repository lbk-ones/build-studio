package dbworker

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"build-studio/internal/queryclock"
	p "build-studio/pkg/agentprotocol"
)

// Exercise a fresh JDBC connection against an in-memory H2 database. No
// download or existing application profile is needed.
func BenchmarkQueryTiming(b *testing.B) {
	jar := os.Getenv("DBWORKER_H2_JAR")
	if jar == "" {
		home, _ := os.UserHomeDir()
		jar = filepath.Join(home, ".m2", "repository", "com", "h2database", "h2", "2.3.232", "h2-2.3.232.jar")
		if _, err := os.Stat(jar); err != nil {
			b.Skip("offline H2 jar not present")
		}
	}
	s, _, err := Open(b.Context(), Config{Java: "java", CacheDir: b.TempDir(), Engine: "h2", Class: "org.h2.Driver", URL: "jdbc:h2:mem:bench", Jars: filepath.SplitList(jar)})
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	for _, cols := range []int{50, 300} {
		b.Run(fmt.Sprintf("50x%d", cols), func(b *testing.B) {
			fields := make([]string, cols)
			for i := range fields {
				fields[i] = fmt.Sprintf("X + %d AS C%d", i, i)
			}
			req := p.DBRequest{Action: "query", SQL: "SELECT " + strings.Join(fields, ",") + " FROM SYSTEM_RANGE(1,50)", Limit: 50}
			for range 30 {
				if _, err := s.Call(b.Context(), req); err != nil {
					b.Fatal(err)
				}
			}
			var sums [6]int64
			for b.Loop() {
				start := queryclock.Now()
				res, err := s.Call(b.Context(), req)
				if err != nil || len(res.Rows) != 50 || len(res.Columns) != cols || res.Timing == nil || res.Timing.JDBC == nil {
					b.Fatalf("invalid result: %v", err)
				}
				j := res.Timing.JDBC
				for i, d := range []int64{queryclock.Since(start).Microseconds(), j.ExecuteUS, j.RowsUS, j.EncodeUS, j.DecodeUS, j.CheckUS} {
					sums[i] += d
				}
			}
			for i, key := range []string{"worker", "execute", "read", "encode", "decode", "check"} {
				b.ReportMetric(float64(sums[i])/float64(b.N), key+"-us/op")
			}
		})
	}
}
