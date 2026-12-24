import java.io.*;
import java.sql.*;
import java.util.*;
import java.util.concurrent.*;

// One process owns exactly one connection. The main thread only reads frames
// and cancels statements; all other JDBC operations run in order on one thread.
public final class AgentJdbc {
    private final ExecutorService executor = Executors.newSingleThreadExecutor();
    private final DataOutputStream output;
    private final DbSession db = new DbSession();
    private volatile Operation active;

    public static void main(String[] args) {
        DataInputStream input = new DataInputStream(new BufferedInputStream(System.in));
        DataOutputStream output = new DataOutputStream(new BufferedOutputStream(System.out));
        // Some vendors print banners or diagnostics to stdout. Never interleave
        // those with the Agent protocol or persist connection diagnostics.
        System.setIn(InputStream.nullInputStream());
        System.setOut(new PrintStream(OutputStream.nullOutputStream()));
        System.setErr(new PrintStream(OutputStream.nullOutputStream()));
        try {
            new AgentJdbc(output).run(input);
            System.exit(0);
        } catch (Throwable error) {
            Runtime.getRuntime().halt(1);
        }
    }

    private AgentJdbc(DataOutputStream output) { this.output = output; }

    private void run(DataInputStream input) throws Exception {
        try {
            while (true) {
                Wire data = new Wire(input);
                if (data.kind == 3) {
                    Operation current = active;
                    if (current != null && current.id == data.id) current.cancel();
                    continue;
                }
                if (data.kind != 1 && data.kind != 2) throw new IOException("Invalid operation");
                Operation op = new Operation(data.id);
                active = op;
                executor.execute(() -> handle(data, op));
            }
        } catch (EOFException done) {
            Operation current = active;
            if (current != null) current.cancel();
        } finally {
            executor.execute(db::close);
            executor.shutdown();
            executor.awaitTermination(2, TimeUnit.SECONDS);
        }
    }

    private void handle(Wire data, Operation op) {
        try {
            Reply reply;
            boolean disconnected = false;
            try {
                op.check();
                if (data.kind == 1) reply = db.open(data);
                else reply = db.execute(op, new Request(data));
            } catch (Exception | LinkageError ex) {
                reply = Reply.failure(ex, db.password, db.flight);
                if (db.conn != null && DbSession.optional(db.conn::isClosed,false)) {
                    disconnected = true;
                    if ("postgresql".equals(db.engine) && reply.error.contains("maxResultBuffer"))
                        reply.error = "PostgreSQL 结果超过驱动缓存上限，连接已关闭。请重连后开启事务分批读取，或缩小查询范围。"
                            + reply.error;
                }
            }
            reply.inTransaction = !disconnected && db.transaction;
            reply.disconnected = disconnected;
            reply.compatibility = db.compatibility;
            active = null;
            data.send(output, reply, op);
            // A fatal driver error or failed session reset can close the socket.
            // Flush the SQL state and detail before releasing the Agent slot.
            if (disconnected) System.exit(0);
        } catch (Throwable fatal) {
            Runtime.getRuntime().halt(1);
        }
    }
}

final class Operation {
    final int id;
    final long started = System.nanoTime();
    long executeNanos, rowsNanos;

    interface JdbcCall<T> { T run() throws SQLException; }

    // A driver can fetch data during execute as well as ResultSet.next().
    // This measures calls into the driver, not server CPU time.
    <T> T execute(JdbcCall<T> call) throws SQLException {
        long start = System.nanoTime();
        try { return call.run(); }
        finally { executeNanos += System.nanoTime() - start; }
    }
    private volatile Statement active;
    private volatile boolean cancelled;
    int timeout;

    Operation(int id) { this.id = id; }

    void check() throws SQLException {
        if (cancelled) throw new SQLException("已取消数据库操作", "57014");
    }

    void track(Statement stmt) throws SQLException {
        active = stmt;
        check();
    }

    void watch(Statement stmt) throws SQLException {
        track(stmt);
        if (timeout > 0) {
            // The Agent also enforces a wall clock timeout, including drivers
            // that do not implement JDBC statement timeouts.
            try { stmt.setQueryTimeout(timeout); }
            catch (SQLException | UnsupportedOperationException | AbstractMethodError ignored) {}
        }
    }

    void cancel() {
        cancelled = true;
        Statement stmt = active;
        if (stmt != null) {
            try { stmt.cancel(); }
            catch (SQLException | UnsupportedOperationException | AbstractMethodError ignored) {}
        }
    }
}
