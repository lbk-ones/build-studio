import java.io.*;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.sql.SQLException;
import java.sql.Types;
import java.util.*;

// Private pipe format. Keep in sync with wire.go, never emit driver logs on it.
final class Wire {
    static final int MAX_FRAME = 4 << 20;
    static final int MAX_COLUMNS = 4096;
    static final int MAX_CELLS = 100000;
    static final int JSON_BUDGET = 2550 << 10;
    final DataInputStream input;
    final int id;
    final int kind;

    Wire(DataInputStream source) throws IOException {
        int size = source.readInt();
        if (size < 5 || size > MAX_FRAME) throw new IOException("Invalid frame");
        byte[] data = new byte[size];
        source.readFully(data);
        input = new DataInputStream(new ByteArrayInputStream(data));
        id = input.readInt();
        kind = input.readUnsignedByte();
    }

    int count(int bound) throws IOException {
        int n = input.readInt();
        if (n < 0 || n > bound) throw new IOException("Invalid field count");
        return n;
    }

    private String string(boolean nullable) throws IOException {
        int n = input.readInt();
        if (nullable && n == -1) return null;
        if (n < 0 || n > input.available()) throw new IOException("Invalid field length");
        return new String(input.readNBytes(n), StandardCharsets.UTF_8);
    }

    String text() throws IOException { return string(false); }

    String[] row(boolean nullable) throws IOException {
        String[] values = new String[count(MAX_COLUMNS)];
        for (int i=0; i<values.length; i++) values[i] = string(nullable);
        return values;
    }

    void finish() throws IOException {
        if (input.available() != 0) throw new IOException("Unexpected fields");
    }

    private static void write(DataOutputStream out, String s) throws IOException {
        byte[] data = (s == null ? "" : s).getBytes(StandardCharsets.UTF_8);
        out.writeInt(data.length);
        out.write(data);
    }

    private static void writeObjects(DataOutputStream out, List<DbObject> objects) throws IOException {
        out.writeInt(objects.size());
        for (DbObject item : objects) {
            write(out, item.catalog());
            write(out, item.schema());
            write(out, item.name());
            write(out, item.type());
            write(out, item.comment());
            write(out, item.ownerTable());
            write(out, item.specificName());
        }
    }

    // Group small cells into contiguous writes. DataOutputStream otherwise
    // synchronizes twice per cell on the underlying ByteArrayOutputStream.
    private static void writeRows(DataOutputStream out, List<String[]> rows) throws IOException {
        out.writeInt(rows.size());
        if (rows.isEmpty()) return;
        ByteBuffer batch = ByteBuffer.allocate(8192);
        for (String[] row : rows) {
            for (String value : row) {
                byte[] data = value == null ? null : value.getBytes(StandardCharsets.UTF_8);
                int n = data == null ? -1 : data.length;
                if (batch.remaining() < 4 + Math.max(0, n)) {
                    out.write(batch.array(), 0, batch.position());
                    batch.clear();
                }
                if (n > batch.capacity() - 4) {
                    out.writeInt(n);
                    out.write(data);
                } else {
                    batch.putInt(n);
                    if (data != null) batch.put(data);
                }
            }
        }
        out.write(batch.array(), 0, batch.position());
    }

    void send(DataOutputStream dest, Reply result, Operation op) throws IOException {
        long start = System.nanoTime();
        ByteArrayOutputStream buf = new ByteArrayOutputStream();
        DataOutputStream out = new DataOutputStream(buf);
        out.writeInt(id);
        write(out, result.error);
        write(out, result.sqlState);
        out.writeInt(result.errorCode);
        out.writeBoolean(result.inTransaction);
        out.writeBoolean(result.disconnected);
        write(out, result.serverId);
        write(out, result.message);
        write(out, result.product);
        write(out, result.version);
        write(out, result.catalog);
        write(out, result.schema);
        write(out, result.compatibility);
        write(out, result.cursor);
        out.writeBoolean(result.more);
        out.writeBoolean(result.streaming);
        out.writeBoolean(result.truncated);
        write(out, result.ddl);
        out.writeBoolean(result.nativeDDL);
        out.writeLong(result.affected);
        out.writeInt(result.columns.size());
        for (Column col : result.columns) {
            write(out, col.name);
            write(out, col.type);
            write(out, col.defaultValue);
            write(out, col.comment);
            out.writeBoolean(col.nullable);
            out.writeBoolean(col.primaryKey);
            out.writeBoolean(col.autoIncrement);
            out.writeBoolean(col.generated);
            out.writeInt(col.size);
            out.writeInt(col.jdbcType);
            out.writeBoolean(col.scale != null);
            if (col.scale != null) out.writeInt(col.scale);
        }
        writeRows(out,result.rows);
        writeObjects(out,result.objects);
        writeObjects(out,result.dependencies);
        out.writeInt(result.indexes.size());
        for (DbIndex index : result.indexes) {
            write(out, index.name());
            out.writeBoolean(index.unique());
            out.writeInt(index.columns().size());
            for (String column : index.columns()) write(out, column);
        }
        out.writeInt(result.foreignKeys.size());
        for (DbForeignKey key : result.foreignKeys) {
            write(out, key.name());
            write(out, key.catalog());
            write(out, key.schema());
            write(out, key.table());
            write(out, key.onUpdate());
            write(out, key.onDelete());
            out.writeInt(key.columns().size());
            for (ForeignColumn pair : key.columns()) {
                write(out, pair.local());
                write(out, pair.referenced());
            }
        }
        out.writeBoolean(id == 0 || result.currentNamespace != null);
        if (id == 0 || result.currentNamespace != null) {
            write(out,result.currentNamespace);
            out.writeBoolean(result.schemaSupported);
            out.writeInt(result.objectKinds.size());
            for (String kind : result.objectKinds) write(out,kind);
            out.writeInt(result.definitionKinds.size());
            for (String kind : result.definitionKinds) write(out,kind);
        }
        // Microseconds fit a signed 32-bit value for the 600 s query limit.
        if (id != 0) {
            long now = System.nanoTime();
            out.writeInt((int)((now - op.started) / 1000));
            out.writeInt((int)(op.executeNanos / 1000));
            out.writeInt((int)(op.rowsNanos / 1000));
            out.writeInt((int)((now - start) / 1000));
        }
        if (buf.size() > MAX_FRAME) throw new IOException("Frame too large");
        dest.writeInt(buf.size());
        buf.writeTo(dest);
        dest.flush();
    }

    // Upper bound on Go JSON encoding, including HTML and control escapes.
    static int jsonBytes(String s) {
        if (s == null) return 4;
        int n = 2;
        for (int i=0; i<s.length(); i++) {
            char c = s.charAt(i);
            if (c < 32 || c == '<' || c == '>' || c == '&' || c == '\u2028' || c == '\u2029') n += 6;
            else if (c == '"' || c == '\\' || (c > 127 && c <= 2047)) n += 2;
            else n += c > 2047 ? 3 : 1;
        }
        return n;
    }
}

final class Request {
    final String action, sql, catalog, schema, table, objectType, cursor, search, ownerTable, specificName;
    final int limit, offset, timeout;
    final String[] types, params;
    final String[][] batch;

    Request(Wire data) throws IOException {
        action = data.text();
        sql = data.text();
        catalog = data.text();
        schema = data.text();
        table = data.text();
        objectType = data.text();
        cursor = data.text();
        search = data.text().toLowerCase(Locale.ROOT);
        ownerTable = data.text();
        specificName = data.text();
        limit = data.count(2000);
        offset = data.count(Integer.MAX_VALUE);
        timeout = data.count(600);
        types = data.row(false);
        // All batch rows share their type declaration. Normalize each column
        // once even when a batch contains one hundred thousand cells.
        for (int i=0; i<types.length; i++) types[i] = SqlText.baseType(types[i]);
        params = data.row(true);
        batch = new String[data.count(1000)][];
        int cells = params.length;
        for (int i=0; i<batch.length; i++) {
            batch[i] = data.row(true);
            cells += batch[i].length;
            if (cells > Wire.MAX_CELLS) throw new IOException("Too many parameters");
        }
        data.finish();
    }
}

final class Reply {
    String error, sqlState, message, product, version, catalog, schema, compatibility, cursor, ddl;
    int errorCode;
    long affected;
    boolean more, streaming, truncated, nativeDDL, inTransaction, disconnected;
    String serverId;
    final List<Column> columns = new ArrayList<>();
    final List<String[]> rows = new ArrayList<>();
    final List<DbObject> objects = new ArrayList<>();
    final List<DbObject> dependencies = new ArrayList<>();
    final List<String> objectKinds = new ArrayList<>();
    final List<String> definitionKinds = new ArrayList<>();
    boolean schemaSupported = true;
    String currentNamespace;
    final List<DbIndex> indexes = new ArrayList<>();
    final List<DbForeignKey> foreignKeys = new ArrayList<>();

    static Reply failure(Throwable err, String secret, boolean flight) {
        Reply out = new Reply();
        if (err instanceof SQLException sql) {
            out.errorCode = sql.getErrorCode();
            out.sqlState = sql.getSQLState();
        }
        String msg = err.getMessage();
        if (msg == null || msg.isBlank()) msg = err.getClass().getSimpleName();
        if (secret != null && !secret.isEmpty()) msg = msg.replace(secret, "******");
        if (flight && connectionFailure(err))
            msg = "Doris Flight SQL 无法连接节点。请确认连接所在主机能访问 FE 和 BE 公告的地址及 arrow_flight_sql_port。"
                + "跨主机部署时请检查是否误用了 127.0.0.1 或 localhost。" + msg;
        out.error = msg.length() > 4096 ? msg.substring(0, 4096) + "…" : msg;
        return out;
    }

    // Arrow can authenticate with the configured FE and then fail on the
    // first USE or fetch. Inspect types only: nested messages can contain
    // credentials, and an arbitrary driver can return a cyclic cause chain.
    private static boolean connectionFailure(Throwable err) {
        for (int i = 0; err != null && i < 16; i++, err = err.getCause()) {
            if (err instanceof java.net.ConnectException || err instanceof java.net.NoRouteToHostException
                    || err instanceof java.net.UnknownHostException || err instanceof java.nio.channels.UnresolvedAddressException)
                return true;
        }
        return false;
    }
}

final class Column {
    String name, type, defaultValue, comment;
    boolean nullable, primaryKey, autoIncrement, generated;
    int size, jdbcType, keyPosition;
    Integer scale;
    boolean supportsScale() {
        return switch (jdbcType) {
            case Types.DECIMAL, Types.NUMERIC, Types.TIME, Types.TIME_WITH_TIMEZONE,
                 Types.TIMESTAMP, Types.TIMESTAMP_WITH_TIMEZONE -> true;
            default -> false;
        };
    }
    int jsonBytes() {
        return 216 + Wire.jsonBytes(name) + Wire.jsonBytes(type)
            + Wire.jsonBytes(defaultValue) + Wire.jsonBytes(comment);
    }
}

record DbObject(String catalog, String schema, String name, String type, String comment,
                String ownerTable, String specificName) {
    DbObject(String catalog, String schema, String name, String type, String comment) {
        this(catalog,schema,name,type,comment,"","");
    }
    int jsonBytes() {
        return 128 + Wire.jsonBytes(catalog) + Wire.jsonBytes(schema) + Wire.jsonBytes(name)
            + Wire.jsonBytes(type) + Wire.jsonBytes(comment) + Wire.jsonBytes(ownerTable) + Wire.jsonBytes(specificName);
    }
}
record DbIndex(String name, boolean unique, List<String> columns) {}
record ForeignColumn(int position, String local, String referenced) {}
record DbForeignKey(String name, String catalog, String schema, String table, String onUpdate,
                    String onDelete, List<ForeignColumn> columns) {}
