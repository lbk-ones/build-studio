import java.io.*;
import java.sql.*;
import java.util.*;

// Hive maps databases to JDBC schemas, but SQL and the navigator address
// tables as database.table. Keep this conversion at the driver boundary.
final class Hive {
    private Hive() {}

    static void checkRuntime(String driverClass) throws IOException, SQLException {
        String name = driverClass.replace('.','/')+".class";
        try (InputStream input = ClassLoader.getSystemResourceAsStream(name)) {
            if (input == null) return;
            DataInputStream classFile = new DataInputStream(input);
            if (classFile.readInt() != 0xCAFEBABE) return;
            classFile.readUnsignedShort();
            int required = classFile.readUnsignedShort()-44;
            int actual = Runtime.version().feature();
            if (required>actual) throw new SQLException("当前 Hive 驱动需要 JDK "+required+
                " 或更高版本，Agent 使用 JDK "+actual+"。请升级 Agent JDK 或切换到 Hive JDBC 4.1.0（JDK 17+）");
        }
    }

    // Hive supports file access and shell transforms inside SELECT.
    private static final Set<String> UNSAFE = Set.of("TRANSFORM","USING","REFLECT","REFLECT2",
        "JAVA_METHOD","IN_FILE","DFS","EXPORT","IMPORT","OVERWRITE");
    static boolean unsafe(String word) { return UNSAFE.contains(word); }

    static void tables(Metadata m) throws SQLException {
        try (ResultSet rs = m.db.conn.getMetaData().getTables(null,m.catalog,"%",null)) {
            m.eachRow(rs,row -> {
                String database = row.getString("TABLE_SCHEM");
                if (database != null && !database.equalsIgnoreCase(m.catalog)) return true;
                String kind = Objects.toString(row.getString("TABLE_TYPE"),"").toUpperCase(Locale.ROOT);
                String type = kind.contains("MATERIALIZED") ? "MATERIALIZED VIEW"
                    : kind.contains("VIEW") ? "VIEW" : "TABLE";
                return m.add(m.catalog,"",row.getString("TABLE_NAME"),type,row.getString("REMARKS"));
            });
        }
    }

    private static String name(Metadata m) throws SQLException {
        return m.db.qualified(m.catalog,"",m.req.table);
    }

    static void columns(Metadata m) throws SQLException {
        // Plain DESCRIBE returns exact types, including nested columns.
        // Depending on the server configuration, partition columns may
        // appear twice (also in a separate section below the normal fields).
        Set<String> names = new HashSet<>();
        m.select("DESCRIBE "+name(m),rs -> {
            String column = rs.getString(1), type = rs.getString(2);
            if (column==null || column.isBlank() || type==null || type.isBlank()
                    || column.startsWith("# ") || !names.add(column)) return true;
            Column c = new Column();
            c.name = column;
            c.type = type.strip();
            c.comment = rs.getString(3);
            c.nullable = true;
            Metadata.readType(c);
            String base = c.type.toLowerCase(Locale.ROOT);
            if (base.startsWith("array<")) c.jdbcType = Types.ARRAY;
            if (base.startsWith("struct<")) c.jdbcType = Types.STRUCT;
            m.addColumn(c);
            return true;
        });
        m.out.message = "Hive 约束和分区请核对原生 DDL。表键不能用于唯一定位现有行。";
    }

    static String definition(Metadata m) throws SQLException {
        StringBuilder ddl = new StringBuilder();
        // Hive returns one result row per line. SHOW CREATE TABLE also
        // returns the complete CREATE VIEW text for a virtual view.
        m.select("SHOW CREATE TABLE "+name(m),rs -> {
            String line = rs.getString(1);
            if (line==null) return true;
            if (ddl.length()+line.length()+1 > Wire.JSON_BUDGET) throw new SQLException("DDL 超出传输限制");
            if (!ddl.isEmpty()) ddl.append('\n');
            ddl.append(line);
            return true;
        });
        return ddl.toString();
    }
}
