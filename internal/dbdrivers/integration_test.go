package dbdrivers_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"build-studio/internal/dbdrivers"
	"build-studio/internal/dbworker"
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
import java.io.DataInputStream;
import java.net.*;
import java.nio.charset.StandardCharsets;
import java.sql.*;
import java.util.Properties;
import java.util.concurrent.*;
public class Probe {
    // No running database or real credentials are needed. Check that pgJDBC
    // fails closed if a server refuses its PostgreSQL SSLRequest.
    static void checkPostgres(Socket peer, String url, CompletableFuture<String> connect) throws Exception {
        peer.setSoTimeout(5000);
        DataInputStream in = new DataInputStream(peer.getInputStream());
        int length = in.readInt();
        int code = in.readInt();
        if (url.endsWith("sslmode=verify-full")) {
            if (length != 8 || code != 80877103) throw new SQLException("Expected SSLRequest");
            peer.getOutputStream().write('N');
            String rejection = connect.get(5, TimeUnit.SECONDS);
            if (!rejection.startsWith("08004:") || in.read() != -1)
                throw new SQLException("Expected rejection without plaintext fallback: " + rejection);
        } else {
            if (length < 9 || length > 65536 || (code >>> 16) != 3) throw new SQLException("Expected StartupMessage");
            String params = new String(in.readNBytes(length - 8), StandardCharsets.UTF_8);
            String database = url.substring(url.lastIndexOf('/') + 1, url.indexOf('?'));
            if (database.isEmpty()) database = "probe";
            if (!params.contains("user\0probe\0") || !params.contains("database\0" + database + "\0"))
                throw new SQLException("Unexpected database or user");
        }
    }
    static void checkSocket(Driver driver, String url) throws Exception {
        try (ServerSocket server = new ServerSocket(0, 1, InetAddress.getByName("127.0.0.1"))) {
            String local = url.replaceFirst("127[.]0[.]0[.]1:[0-9]+", "127.0.0.1:" + server.getLocalPort());
            Properties props = new Properties();
            props.setProperty("user", "probe");
            if (!url.startsWith("jdbc:trino:")) props.setProperty("password", "probe");
            CompletableFuture<String> connect = CompletableFuture.supplyAsync(() -> {
                try (Connection c = driver.connect(local, props)) {
                    if (c != null) try (Statement s = c.createStatement()) {
                        s.execute("SELECT 1"); // ClickHouse opens its HTTP connection lazily
                    }
                    return "Driver returned without a handshake";
                } catch (SQLException ex) {
                    return ex.getSQLState() + ": " + ex;
                }
            });
            server.setSoTimeout(15000);
            try (Socket peer = server.accept()) {
                if (!peer.getInetAddress().isLoopbackAddress()) throw new SQLException("Unexpected peer");
                if (url.startsWith("jdbc:postgresql:")) checkPostgres(peer, url, connect);
            } catch (SocketTimeoutException ex) {
                throw new SQLException("No connection to local probe: " + connect.getNow("timeout"), ex);
            }
        }
    }
    // A successful socket connection does not exercise Flight's allocator.
    // Allocate a small actual Arrow buffer, as the first result batch would.
    static void checkFlightBuffer() throws Exception {
        Class<?> root = Class.forName("org.apache.arrow.driver.jdbc.shaded.org.apache.arrow.memory.RootAllocator");
        try (AutoCloseable alloc = (AutoCloseable) root.getConstructor(long.class).newInstance(1L << 20);
             AutoCloseable buffer = (AutoCloseable) root.getMethod("buffer", long.class).invoke(alloc, 16L)) {
            if (buffer == null) throw new SQLException("Missing Flight buffer");
        }
    }
    public static void main(String[] args) throws Exception {
        Driver d = (Driver) Class.forName(args[0]).getDeclaredConstructor().newInstance();
        if (args[0].equals("org.apache.arrow.driver.jdbc.ArrowFlightJdbcDriver")) checkFlightBuffer();
        for (int i = 1; i < args.length; i++) {
            if (!d.acceptsURL(args[i])) throw new SQLException("Driver rejected " + args[i]);
            if (args[i].startsWith("jdbc:sqlite:") || args[i].startsWith("jdbc:h2:") || args[i].startsWith("jdbc:duckdb:")) {
                try (Connection c = DriverManager.getConnection(args[i]);
                     Statement s = c.createStatement();
                     ResultSet rs = s.executeQuery("SELECT 42")) {
                    if (!rs.next() || rs.getInt(1) != 42) throw new SQLException("Bad result");
                }
            } else if (i == 1 || args[i].startsWith("jdbc:postgresql:")) {
                checkSocket(d, args[i]);
            }
        }
    }
}`
	src := filepath.Join(dir, "Probe.java")
	if err := os.WriteFile(src, []byte(probe), 0600); err != nil {
		t.Fatal(err)
	}
	compile := exec.CommandContext(t.Context(), "javac", "--release", "17", "-encoding", "UTF-8", src)
	compile.Env = append(os.Environ(), dbworker.JDBCEnvironment()...)
	if out, err := compile.CombinedOutput(); err != nil {
		t.Fatalf("compile: %v %s", err, out)
	}
	m, err := dbdrivers.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dbdrivers.Builtins() {
		if dbdrivers.NativeEngine(d.Engine) {
			continue
		}
		t.Run(d.ID, func(t *testing.T) {
			if d.Engine == "iris" && os.Getenv("BUILD_STUDIO_TEST_IRIS_JDBC") != "1" {
				t.Skip("requires separate authorization under https://www.intersystems.com/IERTU/")
			}
			t.Parallel()
			connectDB := "test"
			if d.Port == 0 {
				connectDB = ":memory:"
			}
			plain, err := dbdrivers.JDBCURL(d, "127.0.0.1", d.Port, connectDB, false)
			if err != nil {
				t.Fatal(err)
			}
			resolved, err := m.Install(t.Context(), d.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"-Xmx128m", "-XX:ActiveProcessorCount=1"}
			args = append(args, dbworker.DriverJVMOptions(d.Class)...)
			args = append(args, "-cp", strings.Join(append([]string{dir}, resolved.Jars...), string(os.PathListSeparator)), "Probe", d.Class, plain)
			if secure, err := dbdrivers.JDBCURL(d, "127.0.0.1", d.Port, connectDB, true); err == nil {
				args = append(args, secure)
			} else if d.Engine == "postgresql" {
				t.Fatal(err)
			}
			if d.Engine == "postgresql" {
				for _, database := range []string{"", "测试库"} {
					url, err := dbdrivers.JDBCURL(d, "127.0.0.1", d.Port, database, false)
					if err != nil {
						t.Fatal(err)
					}
					args = append(args, url)
				}
			}
			if d.Port == 0 {
				file, err := dbdrivers.JDBCURL(d, "", 0, filepath.Join(t.TempDir(), "测试 data"), false)
				if err != nil {
					t.Fatal(err)
				}
				args = append(args, file)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "java", args...)
			cmd.Env = append(os.Environ(), dbworker.JDBCEnvironment()...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("load driver: %v %s", err, out)
			}
		})
	}
}
