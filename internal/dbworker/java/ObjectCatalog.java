import java.sql.*;
import java.util.*;

// Non-tabular objects are fetched only when their folder is opened. Keep
// them separate from getTables so they never become SELECT or edit targets.
final class ObjectCatalog {
    private ObjectCatalog() {}

    static void list(Metadata m) throws SQLException {
        String kind = m.req.objectType;
        String engine = m.db.engine;
        String owner = m.db.usesCatalog() ? m.catalog : m.schema;
        Metadata.Each add = row -> m.add(m.catalog,m.db.usesCatalog() ? "" : m.schema,
            row.getString(1),kind,row.getString(2));
        if (engine.equals("generic")) {
            if (!kind.equals("FUNCTION") && !kind.equals("PROCEDURE")) throw unsupported();
            jdbcRoutines(m,kind);
            return;
        }
        if (m.db.sqlite && Set.of("TRIGGER","INDEX").contains(kind)) {
            m.select("SELECT name,tbl_name FROM "+m.db.quote(owner)+
                ".sqlite_schema WHERE type=? AND sql IS NOT NULL ORDER BY name",add,kind.toLowerCase(Locale.ROOT));
            return;
        }
        if (engine.equals("clickhouse") && kind.equals("FUNCTION")) {
            m.select("SELECT name,origin FROM system.functions WHERE origin!='System' ORDER BY name",add);
            return;
        }
        if (Set.of("hive","doris","starrocks").contains(engine) && kind.equals("FUNCTION")) {
            boolean hive = engine.equals("hive");
            String sql = hive ? "SHOW FUNCTIONS" : "SHOW FUNCTIONS FROM "+m.db.quote(owner);
            m.select(sql, row -> {
                String name = row.getString(1);
                if (hive && name.contains(".")) {
                    if (!name.regionMatches(true,0,owner+".",0,owner.length()+1)) return true;
                    name = name.substring(owner.length()+1);
                }
                return m.add(m.catalog,"",name,kind,"");
            });
            return;
        }
        if (engine.equals("oracle") || engine.equals("dm")) {
            if (!Set.of("FUNCTION","PROCEDURE","PACKAGE","SEQUENCE","TRIGGER","SYNONYM","TYPE","INDEX").contains(kind))
                throw unsupported();
            m.select("SELECT object_name,status FROM all_objects WHERE owner=? AND object_type=? ORDER BY object_name",
                add,owner,kind);
            return;
        }
        if (engine.equals("sqlserver")) {
            String types = switch (kind) {
                case "FUNCTION" -> "'FN','IF','TF','FS','FT'";
                case "PROCEDURE" -> "'P','PC'";
                case "TRIGGER" -> "'TR','TA'";
                case "SEQUENCE" -> "'SO'";
                case "SYNONYM" -> "'SN'";
                default -> throw unsupported();
            };
            String sys = m.catalog.isEmpty() ? "sys." : m.db.quote(m.catalog)+".sys.";
            m.select("SELECT o.name,o.type_desc FROM "+sys+"objects o JOIN "+sys+
                "schemas s ON s.schema_id=o.schema_id WHERE s.name=? AND o.type IN ("+types+") ORDER BY o.name",add,owner);
            return;
        }
        if (engine.equals("db2")) {
            switch (kind) {
                case "TRIGGER" -> m.select("SELECT trigname,tabname FROM syscat.triggers WHERE trigschema=? ORDER BY trigname",add,owner);
                case "SEQUENCE" -> m.select("SELECT seqname,remarks FROM syscat.sequences WHERE seqschema=? ORDER BY seqname",add,owner);
                case "FUNCTION","PROCEDURE" -> m.select("SELECT routinename,specificname FROM syscat.routines "+
                    "WHERE routineschema=? AND routinetype=? ORDER BY routinename,specificname",add,owner,kind.substring(0,1));
                default -> throw unsupported();
            }
            return;
        }
        if (engine.equals("gbase") && kind.equals("TRIGGER")) {
            m.select("SELECT g.trigname,t.tabname FROM systriggers g JOIN systables t ON g.tabid=t.tabid "+
                "WHERE g.owner=? ORDER BY g.trigname",add,owner);
            return;
        }
        switch (kind) {
            case "FUNCTION","PROCEDURE" -> {
                if (engine.equals("gbase") || engine.equals("shenzhou")) {
                    jdbcRoutines(m,kind);
                    return;
                }
                String detail = engine.equals("mysql") || engine.equals("mariadb")
                    ? "COALESCE(NULLIF(routine_comment,''),specific_name)" : "specific_name";
                m.select("SELECT routine_name,"+detail+" FROM information_schema.routines "+
                    "WHERE routine_schema=? AND routine_type=? ORDER BY routine_name,specific_name",add,owner,kind);
            }
            case "TRIGGER" -> m.select("SELECT DISTINCT trigger_name,event_object_table FROM information_schema.triggers "+
                "WHERE trigger_schema=? ORDER BY trigger_name,event_object_table",add,owner);
            case "SEQUENCE" -> {
                if (engine.equals("mariadb"))
                    m.select("SELECT table_name,table_comment FROM information_schema.tables "+
                        "WHERE table_schema=? AND table_type='SEQUENCE' ORDER BY table_name",add,owner);
                else if (engine.equals("tidb"))
                    m.select("SELECT sequence_name,`COMMENT` FROM information_schema.sequences "+
                        "WHERE sequence_schema=? ORDER BY sequence_name",add,owner);
                else m.select("SELECT sequence_name,data_type FROM information_schema.sequences "+
                    "WHERE sequence_schema=? ORDER BY sequence_name",add,owner);
            }
            case "EVENT" -> m.select("SELECT event_name,COALESCE(NULLIF(event_comment,''),status) FROM information_schema.events "+
                "WHERE event_schema=? ORDER BY event_name",add,owner);
            case "INDEX" -> {
                if (engine.equals("h2"))
                    m.select("SELECT index_name,table_name FROM information_schema.indexes WHERE index_schema=? ORDER BY index_name",add,owner);
                else if (engine.equals("postgresql"))
                    m.select("SELECT indexname,tablename FROM pg_catalog.pg_indexes WHERE schemaname=? ORDER BY indexname",add,owner);
                else throw unsupported();
            }
            default -> throw unsupported();
        }
    }

    private static SQLException unsupported() { return new SQLException("当前驱动不支持此对象目录","0A000"); }

    private static void jdbcRoutines(Metadata m, String kind) throws SQLException {
        DatabaseMetaData md = m.db.conn.getMetaData();
        String owner = m.pattern(m.schema);
        try (ResultSet rows = kind.equals("FUNCTION") ? md.getFunctions(m.jdbcCatalog(),owner,"%")
                : md.getProcedures(m.jdbcCatalog(),owner,"%")) {
            if (rows == null) throw unsupported();
            m.eachRow(rows,row -> {
                String schema = row.getString(2);
                if (m.db.engine.equals("generic") && !m.schema.isEmpty() && schema != null && !m.schema.equals(schema)) return true;
                return m.add(m.catalog,schema,row.getString(3),kind,row.getString("REMARKS"));
            });
        } catch (SQLFeatureNotSupportedException | UnsupportedOperationException | AbstractMethodError unavailable) {
            throw unsupported();
        }
    }
}
