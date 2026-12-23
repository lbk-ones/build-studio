import java.sql.*;
import java.util.*;

// Non-relational objects are requested separately from JDBC getTables.
// A name's owning table and overload identifier come from typed catalog
// columns. A display comment may change without changing the identity.
final class ObjectCatalog {
    @FunctionalInterface interface Reader { void load(ObjectCatalog catalog) throws SQLException; }
    private final Metadata m;
    private final String kind, owner, schema;

    ObjectCatalog(Metadata m) {
        this.m = m;
        kind = m.req.objectType;
        owner = m.db.usesCatalog() ? m.catalog : m.schema;
        schema = m.db.usesCatalog() ? "" : m.schema;
    }

    static SQLException unsupported() { return new SQLException("当前驱动不支持此对象目录","0A000"); }

    // MetadataAdapter.check has already validated the kind against this
    // connection's manifest. Server objects never inherit a database or schema.
    void load(Reader local) throws SQLException {
        if (kind.equals("BUILTIN TYPE")) {
            // JDBC drivers can report the same type for multiple precision
            // ranges or type codes. There is only one SQL name to insert.
            try (ResultSet rows = m.db.conn.getMetaData().getTypeInfo()) {
                if (rows == null) throw unsupported();
                Set<String> seen = new HashSet<>();
                m.eachRow(rows, row -> {
                    String name = row.getString(1);
                    return !seen.add(name) || m.add("","",name,kind,"");
                });
            } catch (SQLFeatureNotSupportedException | UnsupportedOperationException | AbstractMethodError unavailable) {
                throw unsupported();
            }
        } else if (kind.equals("ROLE") && m.db.hasCatalogParent()) {
            // Doris includes users and grants in later columns. Return names only.
            m.select("SHOW ROLES", row -> m.add("","",row.getString(1),kind,""));
        } else if (kind.equals("SERVER ROLE")) {
            m.select("SELECT name FROM sys.server_principals WHERE type='R' ORDER BY name",
                row -> m.add("","",row.getString(1),kind,""));
        } else if (kind.equals("COLLATION") && m.db.sqlite) {
            m.select("PRAGMA collation_list", row -> m.add("","",row.getString(2),kind,""));
        } else if (kind.equals("COLLATION") || kind.equals("CHARACTER SET")) {
            String sql = kind.equals("COLLATION") ? "SHOW COLLATION" : "SHOW CHARACTER SET";
            m.select(sql, row -> m.add("","",row.getString(1),kind,row.getString(2)));
        } else local.load(this);
    }

    private boolean add(ResultSet row) throws SQLException {
        return m.add(m.catalog,schema,row.getString(1),kind,row.getString(2));
    }

    private boolean owned(ResultSet row) throws SQLException {
        String table = row.getString(2);
        return m.add(new DbObject(m.catalog,schema,row.getString(1),kind,table,table,""));
    }

    private boolean parent(ResultSet row) throws SQLException {
        return m.add(new DbObject(m.catalog,schema,row.getString(1),kind,row.getString(2),row.getString(3),""));
    }

    private boolean routine(ResultSet row, String comment) throws SQLException {
        String specific = row.getString(2);
        return m.add(new DbObject(m.catalog,schema,row.getString(1),kind,
            comment == null || comment.isEmpty() ? specific : comment,"",specific));
    }

    void postgres() throws SQLException {
        switch (kind) {
            case "ROLE","TABLESPACE" -> {
                String source = kind.equals("ROLE") ? "rolname FROM pg_catalog.pg_roles" :
                    "spcname FROM pg_catalog.pg_tablespace";
                if (!m.db.engine.equals("postgresql")) {
                    // Oracle-compatible modes may treat an empty search
                    // parameter as NULL. Use the common filter in those drivers.
                    m.select("SELECT "+source+" ORDER BY 1", row -> m.add("","",row.getString(1),kind,""));
                    return;
                }
                m.select("SELECT name FROM (SELECT "+source+") AS globals(name) "+
                    "WHERE pg_catalog.strpos(pg_catalog.lower(name), ?) > 0 ORDER BY name LIMIT ?::int OFFSET ?::int",
                    row -> m.addPageItem(new DbObject("","",row.getString(1),kind,"")),
                    m.req.search,Integer.toString(m.req.limit+1),Integer.toString(m.req.offset));
            }
            case "INDEX" -> m.select("SELECT indexname,tablename FROM pg_catalog.pg_indexes WHERE schemaname=? ORDER BY indexname",
                this::owned,owner);
            case "EXTENSION" -> m.select("SELECT extname,extversion FROM pg_catalog.pg_extension ORDER BY extname",
                row -> m.add(m.catalog,"",row.getString(1),kind,row.getString(2)));
            // Exclude implicit arrays and the row types of tables and views.
            case "TYPE" -> m.select("""
                SELECT t.typname,pg_catalog.obj_description(t.oid,'pg_type')
                  FROM pg_catalog.pg_type t
                  JOIN pg_catalog.pg_namespace n ON n.oid=t.typnamespace
                  LEFT JOIN pg_catalog.pg_class c ON c.oid=t.typrelid
                 WHERE n.nspname=? AND t.typisdefined
                   AND (t.typtype IN ('e','d','r','m') OR c.relkind='c' OR (t.typtype='b' AND t.typelem=0))
                 ORDER BY t.typname
                """,this::add,owner);
            default -> standard();
        }
    }

    void duckdb() throws SQLException {
        switch (kind) {
            case "EXTENSION" -> m.select("SELECT extension_name,loaded FROM duckdb_extensions() "+
                "WHERE installed OR loaded ORDER BY extension_name",
                row -> m.add("","",row.getString(1),kind,row.getBoolean(2) ? "已加载" : "已安装"));
            case "INDEX" -> m.select("SELECT index_name,table_name FROM duckdb_indexes() "+
                "WHERE database_name=? AND schema_name=? ORDER BY index_name", this::owned,m.catalog,schema);
            case "SEQUENCE" -> m.select("SELECT sequence_name,comment FROM duckdb_sequences() "+
                "WHERE database_name=? AND schema_name=? ORDER BY sequence_name", this::add,m.catalog,schema);
            case "FUNCTION" -> m.select("SELECT function_name,parameters::VARCHAR FROM duckdb_functions() "+
                "WHERE database_name=? AND schema_name=? AND NOT internal AND macro_definition IS NOT NULL "+
                "ORDER BY function_name,2", row -> routine(row,null),m.catalog,schema);
            default -> throw unsupported();
        }
    }

    void trino() throws SQLException {
        switch (kind) {
            case "NODE" -> m.select("SELECT node_id,node_version FROM system.runtime.nodes ORDER BY node_id",
                row -> m.add("","",row.getString(1),kind,row.getString(2)));
            case "FUNCTION" -> {
                if (m.catalog.isEmpty() || schema.isEmpty()) throw new SQLException("请先选择目录和模式");
                // SHOW FUNCTIONS without FROM would mix server built-ins into every schema.
                m.select("SHOW FUNCTIONS FROM "+m.db.quote(m.catalog)+"."+m.db.quote(schema), row -> {
                    String signature = "("+Objects.toString(row.getString(3),"")+")";
                    return m.add(new DbObject(m.catalog,schema,row.getString(1),kind,
                        signature+" → "+row.getString(2),"",signature));
                });
            }
            default -> throw unsupported();
        }
    }

    void h2() throws SQLException {
        switch (kind) {
            case "ROLE" -> m.select("SELECT role_name FROM information_schema.roles ORDER BY role_name",
                row -> m.add("","",row.getString(1),kind,""));
            case "INDEX" -> m.select("SELECT index_name,table_name FROM information_schema.indexes WHERE index_schema=? ORDER BY index_name",
                this::owned,owner);
            default -> standard();
        }
    }

    void sqlite() throws SQLException {
        if (!kind.equals("TRIGGER") && !kind.equals("INDEX")) throw unsupported();
        m.select("SELECT name,tbl_name FROM "+m.db.quote(owner)+
            ".sqlite_schema WHERE type=? AND sql IS NOT NULL ORDER BY name",this::owned,kind.toLowerCase(Locale.ROOT));
    }

    void clickhouse() throws SQLException {
        switch (kind) {
            case "FUNCTION" -> m.select("SELECT name,origin FROM system.functions WHERE origin!='System' ORDER BY name",
                row -> m.add("","",row.getString(1),kind,row.getString(2)));
            case "DISK" -> m.select("SELECT name FROM system.disks ORDER BY name",
                row -> m.add("","",row.getString(1),kind,""));
            case "DICTIONARY" -> m.select("SELECT name,type FROM system.dictionaries WHERE database=? ORDER BY name",
                this::add,owner);
            default -> throw unsupported();
        }
    }

    void showFunctions() throws SQLException {
        if (kind.equals("ROLE") && m.db.engine.equals("hive")) {
            // SHOW ROLES needs administrator access. Current roles are visible to the session.
            m.select("SHOW CURRENT ROLES",row -> m.add("","",row.getString(1),kind,""));
            return;
        }
        if (!kind.equals("FUNCTION") || !m.localMetadata()) throw unsupported();
        boolean hive = m.db.engine.equals("hive");
        String sql = hive ? "SHOW FUNCTIONS" : "SHOW FUNCTIONS FROM "+m.db.quote(owner);
        m.select(sql, row -> {
            String name = row.getString(1);
            if (hive && name.contains(".")) {
                if (!name.regionMatches(true,0,owner+".",0,owner.length()+1)) return true;
                name = name.substring(owner.length()+1);
            }
            return m.add(m.catalog,hive ? "" : m.schema,name,kind,"");
        });
    }

    void oracle() throws SQLException {
        // Query only names available to the current user, never DBA_* views
        // or credentials, hosts and connection strings of database links.
        String global = switch (kind) {
            case "USER" -> "SELECT username FROM all_users ORDER BY username";
            case "ROLE" -> "SELECT role FROM session_roles ORDER BY role";
            case "TABLESPACE" -> "SELECT tablespace_name FROM user_tablespaces ORDER BY tablespace_name";
            default -> "";
        };
        if (!global.isEmpty()) {
            m.select(global, row -> m.add("","",row.getString(1),kind,""));
            return;
        }
        if (kind.equals("DATABASE LINK")) {
            m.select("SELECT db_link FROM all_db_links WHERE owner=? ORDER BY db_link",
                row -> m.add(m.catalog,schema,row.getString(1),kind,""),owner);
            return;
        }
        // Oracle and DM can put an index in another schema. ownerTable is local to
        // the object's namespace, so never attach it to a same-named table.
        if (kind.equals("INDEX") || kind.equals("TRIGGER")) {
            String source = kind.equals("INDEX") ? "all_indexes p ON p.index_name=o.object_name AND p.table_type='TABLE'"
                : "all_triggers p ON p.trigger_name=o.object_name AND p.base_object_type IN ('TABLE','VIEW')";
            m.select("SELECT o.object_name,o.status,p.table_name FROM all_objects o LEFT JOIN "+source+
                " AND p.owner=o.owner AND p.table_owner=o.owner WHERE o.owner=? AND o.object_type=? ORDER BY o.object_name",
                this::parent,owner,kind);
            return;
        }
        m.select("SELECT object_name,status FROM all_objects WHERE owner=? AND object_type=? ORDER BY object_name",
            this::add,owner,kind);
    }

    void iris() throws SQLException {
        // IRIS exposes the parent on TABLE_*, with empty EVENT_OBJECT_*.
        if (kind.equals("TRIGGER"))
            m.select("SELECT DISTINCT trigger_name,table_name FROM information_schema.triggers "+
                "WHERE table_schema=? ORDER BY trigger_name,table_name",this::owned,owner);
        else standard();
    }

    void sqlServer() throws SQLException {
        String sys = m.catalog.isEmpty() ? "sys." : m.db.quote(m.catalog)+".sys.";
        if (kind.equals("DATABASE ROLE")) {
            m.select("SELECT name FROM "+sys+"database_principals WHERE type='R' ORDER BY name",
                row -> m.add(m.catalog,"",row.getString(1),kind,""));
            return;
        }
        if (kind.equals("INDEX")) {
            m.select("SELECT i.name,o.name FROM "+sys+"indexes i JOIN "+sys+"objects o ON o.object_id=i.object_id "+
                "JOIN "+sys+"schemas s ON s.schema_id=o.schema_id WHERE s.name=? AND o.type IN ('U','V') "+
                "AND i.index_id>0 AND i.is_hypothetical=0 ORDER BY i.name,o.name",this::owned,owner);
            return;
        }
        String types = switch (kind) {
            case "FUNCTION" -> "'FN','IF','TF','FS','FT'";
            case "PROCEDURE" -> "'P','PC'";
            case "TRIGGER" -> "'TR','TA'";
            case "SEQUENCE" -> "'SO'";
            case "SYNONYM" -> "'SN'";
            default -> throw unsupported();
        };
        m.select("SELECT o.name,o.type_desc,p.name FROM "+sys+"objects o JOIN "+sys+
            "schemas s ON s.schema_id=o.schema_id LEFT JOIN "+sys+"objects p ON p.object_id=o.parent_object_id AND p.schema_id=o.schema_id "+
            "WHERE s.name=? AND o.type IN ("+types+") ORDER BY o.name",this::parent,owner);
    }

    void db2() throws SQLException {
        switch (kind) {
            case "DATABASE ROLE" -> m.select("SELECT rolename FROM syscat.roles ORDER BY rolename",
                row -> m.add(m.catalog,"",row.getString(1),kind,""));
            case "TABLESPACE" -> m.select("SELECT tbspace FROM syscat.tablespaces ORDER BY tbspace",
                row -> m.add("","",row.getString(1),kind,""));
            case "INDEX" -> m.select("SELECT indname,tabname,CASE WHEN tabschema=indschema THEN tabname END "+
                "FROM syscat.indexes WHERE indschema=? ORDER BY indname",this::parent,owner);
            case "TRIGGER" -> m.select("SELECT trigname,tabname,CASE WHEN tabschema=trigschema THEN tabname END "+
                "FROM syscat.triggers WHERE trigschema=? ORDER BY trigname",this::parent,owner);
            case "SEQUENCE" -> m.select("SELECT seqname,remarks FROM syscat.sequences WHERE seqschema=? ORDER BY seqname",this::add,owner);
            case "FUNCTION","PROCEDURE" -> m.select("SELECT routinename,specificname FROM syscat.routines "+
                "WHERE routineschema=? AND routinetype=? ORDER BY routinename,specificname",row -> routine(row,null),owner,kind.substring(0,1));
            default -> throw unsupported();
        }
    }

    void vendorRoutines() throws SQLException {
        if (kind.equals("FUNCTION") || kind.equals("PROCEDURE")) jdbcRoutines();
        else if (m.db.engine.equals("gbase") && kind.equals("TRIGGER"))
            m.select("SELECT g.trigname,t.tabname FROM systriggers g JOIN systables t ON g.tabid=t.tabid "+
                "WHERE g.owner=? ORDER BY g.trigname",this::owned,owner);
        else standard();
    }

    void standard() throws SQLException {
        switch (kind) {
            case "INDEX" -> m.select("SELECT DISTINCT index_name,table_name FROM information_schema.statistics "+
                "WHERE table_schema=? ORDER BY index_name,table_name",this::owned,owner);
            case "FUNCTION","PROCEDURE" -> {
                boolean comments = m.db.engine.equals("mysql") || m.db.engine.equals("mariadb");
                m.select("SELECT routine_name,specific_name"+(comments ? ",routine_comment" : "")+
                    " FROM information_schema.routines WHERE routine_schema=? AND routine_type=? ORDER BY routine_name,specific_name",
                    row -> routine(row,comments ? row.getString(3) : null),owner,kind);
            }
            case "TRIGGER" -> m.select("SELECT DISTINCT trigger_name,event_object_table FROM information_schema.triggers "+
                "WHERE trigger_schema=? ORDER BY trigger_name,event_object_table",this::owned,owner);
            case "SEQUENCE" -> {
                if (m.db.engine.equals("mariadb"))
                    m.select("SELECT table_name,table_comment FROM information_schema.tables "+
                        "WHERE table_schema=? AND table_type='SEQUENCE' ORDER BY table_name",this::add,owner);
                else if (m.db.engine.equals("tidb"))
                    m.select("SELECT sequence_name,`COMMENT` FROM information_schema.sequences "+
                        "WHERE sequence_schema=? ORDER BY sequence_name",this::add,owner);
                else m.select("SELECT sequence_name,data_type FROM information_schema.sequences "+
                    "WHERE sequence_schema=? ORDER BY sequence_name",this::add,owner);
            }
            case "EVENT" -> m.select("SELECT event_name,COALESCE(NULLIF(event_comment,''),status) FROM information_schema.events "+
                "WHERE event_schema=? ORDER BY event_name",this::add,owner);
            default -> throw unsupported();
        }
    }

    private static ResultSet routines(DatabaseMetaData md, String kind, String catalog, String owner, String name) throws SQLException {
        return switch (kind) {
            case "FUNCTION" -> md.getFunctions(catalog,owner,name);
            case "PROCEDURE" -> md.getProcedures(catalog,owner,name);
            default -> throw unsupported();
        };
    }

    void jdbcRoutines() throws SQLException {
        DatabaseMetaData md = m.db.conn.getMetaData();
        try (ResultSet rows = routines(md,kind,m.jdbcCatalog(),m.pattern(m.schema),"%")) {
            if (rows == null) throw unsupported();
            m.eachRow(rows,row -> {
                String schema = row.getString(2);
                if (m.db.engine.equals("generic") && !m.schema.isEmpty() && schema != null && !m.schema.equals(schema)) return true;
                String id = DbSession.optional(() -> row.getString("SPECIFIC_NAME"),"");
                return m.add(new DbObject(m.catalog,schema,row.getString(3),kind,row.getString("REMARKS"),"",id));
            });
        } catch (SQLFeatureNotSupportedException | UnsupportedOperationException | AbstractMethodError unavailable) {
            throw unsupported();
        }
    }

    static void filterJDBC(DatabaseMetaData md, Set<String> kinds) {
        try (ResultSet rows = md.getTableTypes()) {
            Set<String> types = new HashSet<>();
            while (rows != null && rows.next()) {
                String type = rows.getString(1);
                if (type != null) types.add(type.toUpperCase(Locale.ROOT));
            }
            if (!types.isEmpty()) {
                if (!types.contains("TABLE") && !types.contains("BASE TABLE")) kinds.remove("TABLE");
                if (!types.contains("VIEW")) kinds.remove("VIEW");
            }
        } catch (SQLException | UnsupportedOperationException | AbstractMethodError unavailable) {
            // Some drivers implement getTables without getTableTypes.
        }
        // supportsStoredProcedures describes execution, not metadata. Test
        // each method with an exact pattern instead of enumerating routines.
        for (String kind : List.of("FUNCTION","PROCEDURE")) {
            if (!kinds.contains(kind)) continue;
            try (ResultSet rows = routines(md,kind,null,null,"BuildStudioMetadataProbe")) {
                if (rows == null) kinds.remove(kind);
            } catch (SQLFeatureNotSupportedException | UnsupportedOperationException | AbstractMethodError unavailable) {
                kinds.remove(kind);
            } catch (SQLException e) {
                if ("0A000".equals(e.getSQLState())) kinds.remove(kind);
            }
        }
    }
}
