import java.io.*;
import java.nio.charset.StandardCharsets;
import java.sql.*;
import java.util.*;

// Both JDBC cursors and resumable table reads share the same lifetime,
// per-session limit, cancellation and release protocol.
interface PageSource extends AutoCloseable {
    Reply page(Operation op, int limit) throws Exception;
    @Override void close() throws SQLException;
}

// Forward-only JDBC cursor. Never re-run SQL or lose a row at a byte boundary.
final class Cursor implements PageSource {
    private static final int CELL_BYTES = 64 << 10;
    static final String CUT = "…[已截断]";
    private final Statement stmt;
    private final ResultSet rows;
    private final boolean sqlite;
    private final List<Column> columns = new ArrayList<>();
    private int budget = Wire.JSON_BUDGET;
    private final Deque<Row> pending = new ArrayDeque<>();
    private final boolean streaming;
    private boolean started, positioned;

    Cursor(Statement stmt, ResultSet rows, boolean sqlite) throws SQLException {
        this(stmt,rows,sqlite,false);
    }

    Cursor(Statement stmt, ResultSet rows, boolean sqlite, boolean streaming) throws SQLException {
        this.stmt = stmt;
        this.rows = rows;
        this.sqlite = sqlite;
        this.streaming = streaming;
        ResultSetMetaData meta = rows.getMetaData();
        int count = meta.getColumnCount();
        if (count <= 0 || count > Wire.MAX_COLUMNS) throw new SQLException("结果列数超限，请缩小字段范围");
        for (int i=1; i<=count; i++) {
            Column column = new Column();
            column.name = meta.getColumnLabel(i);
            column.jdbcType = meta.getColumnType(i);
            column.type = meta.getColumnTypeName(i);
            if (column.supportsScale()) {
                int index = i;
                column.scale = DbSession.optional(() -> meta.getScale(index),null);
            }
            try {
                column.size = meta.getPrecision(i);
                column.nullable = meta.isNullable(i) != ResultSetMetaData.columnNoNulls;
                column.autoIncrement = meta.isAutoIncrement(i);
            } catch (SQLException | UnsupportedOperationException ignored) {
                column.nullable = true;
            }
            Metadata.normalizeCharacterType(column);
            budget -= column.jsonBytes();
            if (budget <= 0) throw new SQLException("结果列信息过大，请缩小字段范围");
            columns.add(column);
        }
    }

    @Override public Reply page(Operation op, int limit) throws Exception {
        long start = System.nanoTime();
        try { return readPage(op,limit); }
        finally { op.rowsNanos += System.nanoTime() - start; }
    }

    private Reply readPage(Operation op, int limit) throws Exception {
        // Do not mutate a running statement's JDBC timeout or fetch options.
        // A fetch has its own wall-clock deadline in the Agent.
        op.track(stmt);
        Reply out = new Reply();
        out.columns.addAll(columns);
        int left = budget;
        int max = Math.min(limit, Wire.MAX_CELLS / columns.size());
        boolean first = !started;
        if (first) {
            started = true;
            positioned = rows.next();
        }
        while ((!pending.isEmpty() || positioned) && out.rows.size() < max) {
            op.check();
            Row row = pending.isEmpty() ? takeRow(op) : pending.removeFirst();
            if (row.bytes > left) {
                if (out.rows.isEmpty()) throw new SQLException("单行数据超出传输限制，请减少查询列数");
                pending.addFirst(row);
                break;
            }
            left -= row.bytes;
            out.truncated |= row.truncated;
            out.rows.add(row.cells);
        }
        // Connector/J permits no other command until the streaming response
        // ends. Detach small results so they still support interleaved queries.
        // Share the first page's byte/cell budgets, plus one boundary row.
        if (first && streaming && pending.isEmpty()) {
            int cap = Math.min(4096, Wire.MAX_CELLS / columns.size());
            while (positioned && left > 0 && out.rows.size() + pending.size() < cap) {
                Row row = takeRow(op);
                pending.addLast(row);
                left -= row.bytes;
            }
        }
        out.more = positioned || !pending.isEmpty();
        out.streaming = streaming && positioned;
        return out;
    }

    private Row takeRow(Operation op) throws Exception {
        Row row = readRow(op);
        positioned = rows.next();
        return row;
    }

    private record Row(String[] cells, int bytes, boolean truncated) {}

    private Row readRow(Operation op) throws Exception {
        String[] cells = new String[columns.size()];
        int bytes = 4;
        boolean truncated = false;
        for (int i=0; i<cells.length; i++) {
            op.check();
            int type = columns.get(i).jdbcType;
            String value;
            if (sqlite) {
                Object cell = rows.getObject(i+1);
                value = cell instanceof byte[] binary ? hex(binary) : rows.getString(i+1);
            } else {
                value = switch (type) {
                    case Types.BINARY, Types.VARBINARY, Types.LONGVARBINARY, Types.BLOB -> binary(i+1);
                    case Types.CLOB, Types.NCLOB, Types.LONGVARCHAR, Types.LONGNVARCHAR -> clob(i+1);
                    default -> rows.getString(i+1);
                };
            }
            if (value != null && value.length() > CELL_BYTES/3) {
                // Clamp by UTF-8 length, retaining complete Unicode code points.
                byte[] encoded = value.substring(0, Math.min(value.length(), CELL_BYTES+1))
                    .getBytes(StandardCharsets.UTF_8);
                if (encoded.length > CELL_BYTES) {
                    int end = CELL_BYTES;
                    while (end > 0 && (encoded[end] & 0xc0) == 0x80) end--;
                    value = new String(encoded, 0, end, StandardCharsets.UTF_8) + CUT;
                    truncated = true;
                }
            }
            bytes += 1 + Wire.jsonBytes(value);
            if (bytes > budget) throw new SQLException("单行数据超出传输限制，请减少查询列数");
            cells[i] = value;
        }
        return new Row(cells,bytes,truncated);
    }

    private static String hex(byte[] data) {
        if (data == null) return null;
        return "0x" + HexFormat.of().formatHex(data,0,Math.min(data.length,CELL_BYTES/2));
    }

    private String binary(int i) throws Exception {
        try (InputStream input = rows.getBinaryStream(i)) {
            return input == null ? null : hex(input.readNBytes(CELL_BYTES/2));
        } catch (SQLFeatureNotSupportedException | UnsupportedOperationException ignored) {
            return hex(rows.getBytes(i));
        }
    }

    private String clob(int i) throws Exception {
        try (Reader reader = rows.getCharacterStream(i)) {
            if (reader == null) return null;
            char[] chars = new char[1024];
            StringBuilder value = new StringBuilder();
            while (value.length() <= CELL_BYTES) {
                int chunk = reader.read(chars, 0, Math.min(chars.length,CELL_BYTES+1-value.length()));
                if (chunk <= 0) break;
                value.append(chars,0,chunk);
            }
            return value.toString();
        } catch (SQLFeatureNotSupportedException | UnsupportedOperationException ignored) {
            return rows.getString(i);
        }
    }

    @Override public void close() throws SQLException {
        if (streaming && positioned) {
            // Connector/J drains unread packets here. A failed drain cannot
            // leave the socket eligible for the next pooled request.
            try {
                rows.close();
                stmt.close();
            } catch (SQLException | RuntimeException failure) {
                throw new SQLNonTransientConnectionException("关闭 Doris 结果流失败，已隔离当前连接","08S01",failure);
            }
            return;
        }
        try { rows.close(); } catch (SQLException ignored) {}
        try { stmt.close(); } catch (SQLException ignored) {}
    }
}
