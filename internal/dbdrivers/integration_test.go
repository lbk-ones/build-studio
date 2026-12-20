package dbdrivers

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestJDBCDownloads is intentionally opt-in. It exercises the public download
// path, then asks each driver in a fresh JVM to validate both URL variants.
// No network database or credentials are needed for this test.
func TestJDBCDownloads(t *testing.T) {
	if os.Getenv("BUILD_STUDIO_TEST_JDBC") != "1" {
		t.Skip("set BUILD_STUDIO_TEST_JDBC=1 to fetch JDBC libraries and run the Java 17+ smoke test")
	}
	dir := t.TempDir()
	const probe = `
import java.net.*;
import java.sql.*;
import java.util.Properties;
import java.util.concurrent.*;
public class Probe {
    // Require the driver to parse the URL and open the socket. The peer speaks
    // no DB protocol, so no real database or working credentials are needed.
    static void checkSocket(Driver driver, String url) throws Exception {
        try (ServerSocket server = new ServerSocket(0, 1, InetAddress.getByName("127.0.0.1"))) {
            String local = url.replaceFirst("127[.]0[.]0[.]1:[0-9]+", "127.0.0.1:" + server.getLocalPort());
            Properties props = new Properties();
            props.setProperty("user", "probe");
            props.setProperty("password", "probe");
            CompletableFuture<String> connect = CompletableFuture.supplyAsync(() -> {
                try (Connection c = driver.connect(local, props)) {
                    if (c != null) try (Statement s = c.createStatement()) {
                        s.execute("SELECT 1"); // ClickHouse opens its HTTP connection lazily
                    }
                    return "Driver returned without a handshake";
                } catch (SQLException ex) {
                    return ex.toString();
                }
            });
            server.setSoTimeout(15000);
            try (Socket peer = server.accept()) {
                if (!peer.getInetAddress().isLoopbackAddress()) throw new SQLException("Unexpected peer");
            } catch (SocketTimeoutException ex) {
                throw new SQLException("No connection to local probe: " + connect.getNow("timeout"), ex);
            }
        }
    }
    public static void main(String[] args) throws Exception {
        Driver d = (Driver) Class.forName(args[0]).getDeclaredConstructor().newInstance();
        for (int i = 1; i < args.length; i++) {
            if (!d.acceptsURL(args[i])) throw new SQLException("Driver rejected " + args[i]);
            if (args[i].startsWith("jdbc:sqlite:") || args[i].startsWith("jdbc:h2:")) {
                try (Connection c = DriverManager.getConnection(args[i]);
                     Statement s = c.createStatement();
                     ResultSet rs = s.executeQuery("SELECT 42")) {
                    if (!rs.next() || rs.getInt(1) != 42) throw new SQLException("Bad result");
                }
            } else if (i == 1) {
                checkSocket(d, args[i]);
            }
        }
    }
}`
	src := filepath.Join(dir, "Probe.java")
	if err := os.WriteFile(src, []byte(probe), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "javac", "--release", "17", src).CombinedOutput(); err != nil {
		t.Fatalf("compile: %v %s", err, out)
	}
	m, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range Builtins() {
		t.Run(d.ID, func(t *testing.T) {
			t.Parallel()
			connectDB := "test"
			if d.Port == 0 {
				connectDB = ":memory:"
			}
			plain, err := JDBCURL(d, "127.0.0.1", d.Port, connectDB, false)
			if err != nil {
				t.Fatal(err)
			}
			resolved, err := m.Install(t.Context(), d.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"-Xmx128m", "-XX:ActiveProcessorCount=1", "--add-opens=java.base/java.nio=ALL-UNNAMED", "-cp",
				strings.Join(append([]string{dir}, resolved.Jars...), string(os.PathListSeparator)), "Probe", d.Class, plain}
			if secure, err := JDBCURL(d, "127.0.0.1", d.Port, connectDB, true); err == nil {
				args = append(args, secure)
			}
			if d.Port == 0 {
				file, err := JDBCURL(d, "", 0, filepath.Join(t.TempDir(), "测试 data"), false)
				if err != nil {
					t.Fatal(err)
				}
				args = append(args, file)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "java", args...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("load driver: %v %s", err, out)
			}
		})
	}
}
