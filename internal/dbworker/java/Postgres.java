import java.sql.*;
import java.time.*;
import java.util.*;

// PostgreSQL connections cannot cross database boundaries. Object names are
// exact data parameters even when a schema contains %, _ or a double quote.
final class Postgres {
    private Postgres() {}

    // The pgJDBC adaptive estimate is based on previous rows. A narrow
    // prefix followed by large values can fill maxResultBuffer in a single
    // fetch. Bound both the initial fetch and subsequent adaptive fetches.
    static final int FETCH_ROWS = 16;

    static boolean bind(PreparedStatement stmt, int position, String type, String value) throws SQLException {
        if (value == null) {
            stmt.setNull(position,Types.NULL);
            return true;
        }
        // Keep typed JDBC parameters for scalars and bytea. For arbitrary
        // enums, arrays, ranges, inet, interval, composites and extensions use
        // pgJDBC's unspecified OID. The server infers the input type from the
        // target expression, without splicing type names or values into SQL.
        switch (type) {
            case "BINARY","BLOB","VARBINARY","BYTEA","LONGVARBINARY","BOOL","BOOLEAN",
                 "INTEGER","BIGINT","SMALLINT","INT","INT2","INT4","INT8","SERIAL","BIGSERIAL",
                 "FLOAT8","DOUBLE PRECISION","DOUBLE","FLOAT","UUID","JSON","JSONB",
                 "VARCHAR","TEXT","CHARACTER VARYING","" -> { return false; }
            case "REAL","FLOAT4" -> stmt.setFloat(position,Float.parseFloat(value));
            case "DECIMAL","NUMERIC" -> {
                if (!value.equalsIgnoreCase("NaN") && !infinite(value)) return false;
                stmt.setObject(position,value,Types.OTHER);
            }
            case "DATE" -> {
                if (infinite(value)) stmt.setObject(position,value,Types.OTHER);
                else stmt.setObject(position,LocalDate.parse(value));
            }
            case "TIMESTAMP","TIMESTAMP WITHOUT TIME ZONE" -> {
                if (infinite(value)) stmt.setObject(position,value,Types.OTHER);
                else stmt.setObject(position,value.length() == 10 ? LocalDate.parse(value).atStartOfDay()
                    : LocalDateTime.parse(value.replace(' ','T')));
            }
            default -> stmt.setObject(position,value,Types.OTHER);
        }
        return true;
    }

    private static boolean infinite(String value) {
        return value.equalsIgnoreCase("infinity") || value.equalsIgnoreCase("-infinity");
    }

    static void checkContext(Metadata m) throws SQLException {
        checkCatalog(m.db,m.catalog);
        if (m.req.action.equals("objects") && Set.of("ROLE","TABLESPACE","EXTENSION").contains(m.req.objectType)) return;
        if (m.schema.isEmpty() && !m.req.action.equals("catalogs") && !m.req.action.equals("schemas"))
            throw new SQLException("当前 search_path 没有可用模式，请选择目标模式","3F000");
    }

    // Check privileges without reading any server objects or sensitive role
    // attributes. A denied optional probe must not break a normal connection.
    static void filterCatalogs(DbSession db, Set<String> kinds) {
        try (Statement stmt = db.conn.createStatement();
             ResultSet rs = stmt.executeQuery("""
                 SELECT pg_catalog.has_table_privilege('pg_catalog.pg_roles','SELECT'),
                        pg_catalog.has_table_privilege('pg_catalog.pg_tablespace','SELECT'),
                        pg_catalog.has_table_privilege('pg_catalog.pg_rewrite','SELECT') AND
                        pg_catalog.has_table_privilege('pg_catalog.pg_depend','SELECT'),
                        pg_catalog.has_table_privilege('pg_catalog.pg_type','SELECT'),
                        EXISTS (SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
                           WHERE n.nspname='pg_catalog' AND c.relname='pg_extension'
                             AND pg_catalog.has_table_privilege(c.oid,'SELECT'))
                 """)) {
            if (rs.next()) {
                if (!rs.getBoolean(1)) kinds.remove("ROLE");
                if (!rs.getBoolean(2)) kinds.remove("TABLESPACE");
                db.canReadViewDependencies = rs.getBoolean(3);
                if (!rs.getBoolean(4)) kinds.remove("TYPE");
                if (!rs.getBoolean(5)) kinds.remove("EXTENSION");
            }
        } catch (SQLException | UnsupportedOperationException unavailable) {
            kinds.remove("ROLE");
            kinds.remove("TABLESPACE");
            kinds.remove("TYPE");
            kinds.remove("EXTENSION");
        }
    }

    // pg_depend records individual column uses. A view points to each
    // relation once, irrespective of how many columns it reads.
    static void viewDependencies(Metadata m) throws SQLException {
        if (!m.db.canReadViewDependencies) return;
        m.select("""
            SELECT DISTINCT n.nspname, t.relname,
                   CASE t.relkind WHEN 'v' THEN 'VIEW' WHEN 'm' THEN 'MATERIALIZED VIEW'
                        WHEN 'f' THEN 'FOREIGN TABLE' ELSE 'TABLE' END
              FROM pg_catalog.pg_class v
              JOIN pg_catalog.pg_namespace s ON s.oid=v.relnamespace
              JOIN pg_catalog.pg_rewrite r ON r.ev_class=v.oid AND r.rulename='_RETURN'
              JOIN pg_catalog.pg_depend d ON d.objid=r.oid AND d.classid='pg_catalog.pg_rewrite'::pg_catalog.regclass
                   AND d.refclassid='pg_catalog.pg_class'::pg_catalog.regclass
              JOIN pg_catalog.pg_class t ON t.oid=d.refobjid AND t.oid<>v.oid
              JOIN pg_catalog.pg_namespace n ON n.oid=t.relnamespace
             WHERE s.nspname=? AND v.relname=? AND v.relkind IN ('v','m')
               AND t.relkind IN ('r','p','v','m','f') AND pg_catalog.has_schema_privilege(n.oid,'USAGE')
             ORDER BY 1,2 LIMIT 2001
            """, row -> m.addDependency(new DbObject(m.catalog,row.getString(1),row.getString(2),row.getString(3),"")),
            m.schema,m.req.table);
    }

    static void checkCatalog(DbSession db, String catalog) throws SQLException {
        if (!catalog.isEmpty() && !catalog.equals(db.catalog))
            throw new SQLException("PostgreSQL 跨库浏览需要连接目标数据库","3D000");
    }

    private static final String SCHEMAS = """
        SELECT n.nspname, n.nspname, 'SCHEMA', pg_catalog.obj_description(n.oid,'pg_namespace')
          FROM pg_catalog.pg_namespace n
         WHERE n.nspname !~ '^pg_toast' AND NOT pg_catalog.pg_is_other_temp_schema(n.oid)
           AND pg_catalog.has_schema_privilege(n.oid, 'USAGE')
           AND pg_catalog.strpos(pg_catalog.lower(n.nspname), ?) > 0
         ORDER BY n.nspname LIMIT ?::int OFFSET ?::int
        """;
    private static final String TABLES = """
        SELECT n.nspname, c.relname, CASE c.relkind
                   WHEN 'v' THEN 'VIEW' WHEN 'm' THEN 'MATERIALIZED VIEW'
                   WHEN 'f' THEN 'FOREIGN TABLE' ELSE 'TABLE' END,
               pg_catalog.obj_description(c.oid,'pg_class')
          FROM pg_catalog.pg_class c
          JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
         WHERE n.nspname=? AND c.relkind IN ('r','p','v','m','f')
           AND (CASE c.relkind WHEN 'v' THEN 'VIEW' WHEN 'm' THEN 'MATERIALIZED VIEW'
                WHEN 'f' THEN 'FOREIGN TABLE' ELSE 'TABLE' END = ? OR ? = '')
           AND pg_catalog.strpos(pg_catalog.lower(c.relname), ?) > 0
           AND (? = '' OR c.relname = ?)
         ORDER BY c.relname LIMIT ?::int OFFSET ?::int
        """;

    static void objects(Metadata m, boolean schemas) throws SQLException {
        String limit = Integer.toString(m.req.limit+1), offset = Integer.toString(m.req.offset);
        Metadata.Each each = rs -> m.addPageItem(new DbObject(m.catalog,rs.getString(1),rs.getString(2),
            rs.getString(3),rs.getString(4)));
        if (schemas) m.select(SCHEMAS,each,m.req.search,limit,offset);
        else m.select(TABLES,each,m.schema,m.req.objectType,m.req.objectType,m.req.search,m.req.table,m.req.table,limit,offset);
    }

    static void enrich(Metadata m) throws SQLException {
        // IDENTITY ALWAYS is not a writable BY DEFAULT identity. JDBC alone
        // exposes both as auto-incrementing in current pgJDBC versions.
        boolean identity = m.out.columns.stream().anyMatch(c -> c.autoIncrement);
        for (Column col : m.out.columns) {
            if (col.generated) col.defaultValue = null;
        }
        if (!identity || m.db.conn.getMetaData().getDatabaseMajorVersion() < 10) return;
        Set<String> always = new HashSet<>();
        m.select("""
            SELECT a.attname FROM pg_catalog.pg_attribute a
              JOIN pg_catalog.pg_class c ON c.oid=a.attrelid
              JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
             WHERE n.nspname=? AND c.relname=? AND a.attnum>0 AND NOT a.attisdropped
               AND a.attidentity='a'
            """, row -> { always.add(row.getString(1)); return true; },m.schema,m.req.table);
        for (Column col : m.out.columns) {
            if (always.contains(col.name)) {
                col.generated = true;
                col.defaultValue = null;
            }
        }
    }


    // Resolve the relation once by exact namespace and name. A single SQL
    // statement gives all fragments one MVCC snapshot, even in autocommit.
    // The server handles quotation of identifiers, literals and expressions.
    private static final String CATALOG = """
        WITH t AS (
            SELECT c.oid, c.relkind, c.relpersistence, c.reloptions, c.relispartition,
                   c.relpartbound, c.relispopulated, c.relrowsecurity,
                   pg_catalog.format('%I.%I',n.nspname,c.relname) AS name,
                   CASE c.relkind WHEN 'm' THEN 'MATERIALIZED VIEW' WHEN 'v' THEN 'VIEW'
                       ELSE 'TABLE' END AS kind,
                   CASE c.relpersistence WHEN 'u' THEN 'UNLOGGED ' WHEN 't' THEN 'TEMPORARY '
                       ELSE '' END AS persistence,
                   CASE WHEN c.reloptions IS NULL THEN ''
                        ELSE ' WITH ('||pg_catalog.array_to_string(c.reloptions,', ')||')' END AS options,
                   CASE WHEN s.oid IS NULL THEN '' ELSE pg_catalog.format(' TABLESPACE %I',s.spcname) END AS space
              FROM pg_catalog.pg_class c
              JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
              LEFT JOIN pg_catalog.pg_tablespace s ON s.oid=c.reltablespace
             WHERE n.nspname=? AND c.relname=? AND c.relkind IN ('r','p','v','m','f')
        ), seq AS (
            SELECT q.oid, d.refobjsubid AS num, d.deptype, q.relpersistence,
                   pg_catalog.format('%I.%I',n.nspname,q.relname) AS name,
                   pg_catalog.format_type(s.seqtypid,NULL) AS type,
                   pg_catalog.format('START WITH %s INCREMENT BY %s MINVALUE %s MAXVALUE %s CACHE %s %s',
                        s.seqstart,s.seqincrement,s.seqmin,s.seqmax,s.seqcache,
                        CASE WHEN s.seqcycle THEN 'CYCLE' ELSE 'NO CYCLE' END) AS options
              FROM t JOIN pg_catalog.pg_depend d ON d.refobjid=t.oid
                   AND d.refclassid='pg_catalog.pg_class'::regclass AND d.classid=d.refclassid
                   AND d.refobjsubid>0 AND d.deptype IN ('a','i')
              JOIN pg_catalog.pg_class q ON q.oid=d.objid AND q.relkind='S'
              JOIN pg_catalog.pg_namespace n ON n.oid=q.relnamespace
              JOIN pg_catalog.pg_sequence s ON s.seqrelid=q.oid
        ), cols AS (
            SELECT a.attnum, a.attname, a.attislocal,
                   pg_catalog.format('%I %s',a.attname,pg_catalog.format_type(a.atttypid,a.atttypmod))
                   || CASE WHEN co.oid IS NOT NULL THEN pg_catalog.format(' COLLATE %I.%I',ns.nspname,co.collname)
                           ELSE '' END
                   || CASE WHEN a.attidentity IN ('a','d') THEN
                               ' GENERATED '||CASE WHEN a.attidentity='a' THEN 'ALWAYS' ELSE 'BY DEFAULT' END
                               ||' AS IDENTITY'||COALESCE(' (SEQUENCE NAME '||seq.name||' '||seq.options||')','')
                           WHEN pg_catalog.to_jsonb(a)->>'attgenerated' IN ('s','v') THEN
                               ' GENERATED ALWAYS AS ('||pg_catalog.pg_get_expr(ad.adbin,ad.adrelid)||') '
                               ||CASE WHEN pg_catalog.to_jsonb(a)->>'attgenerated'='s' THEN 'STORED' ELSE 'VIRTUAL' END
                           WHEN ad.oid IS NOT NULL THEN ' DEFAULT '||pg_catalog.pg_get_expr(ad.adbin,ad.adrelid)
                           ELSE '' END
                   || CASE WHEN a.attnotnull THEN ' NOT NULL' ELSE '' END AS definition,
                   pg_catalog.col_description(a.attrelid,a.attnum) AS comment
              FROM t JOIN pg_catalog.pg_attribute a ON a.attrelid=t.oid AND a.attnum>0 AND NOT a.attisdropped
              JOIN pg_catalog.pg_type ty ON ty.oid=a.atttypid
              LEFT JOIN pg_catalog.pg_collation co ON co.oid=a.attcollation AND a.attcollation<>ty.typcollation
              LEFT JOIN pg_catalog.pg_namespace ns ON ns.oid=co.collnamespace
              LEFT JOIN pg_catalog.pg_attrdef ad ON ad.adrelid=a.attrelid AND ad.adnum=a.attnum
              LEFT JOIN seq ON seq.num=a.attnum AND seq.deptype='i'
        ), parents AS (
            SELECT pg_catalog.string_agg(pg_catalog.format('%I.%I',n.nspname,c.relname),', '
                                         ORDER BY i.inhseqno) AS names
              FROM t JOIN pg_catalog.pg_inherits i ON i.inhrelid=t.oid
              JOIN pg_catalog.pg_class c ON c.oid=i.inhparent
              JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
        ), cons AS (
            SELECT c.oid, c.contype, c.conname, c.conindid,
                   pg_catalog.pg_get_constraintdef(c.oid,false) AS definition,
                   pg_catalog.obj_description(c.oid,'pg_constraint') AS comment
              FROM t JOIN pg_catalog.pg_constraint c ON c.conrelid=t.oid
             WHERE c.conislocal AND c.contype IN ('p','u','c','x','f')
               AND COALESCE(pg_catalog.to_jsonb(c)->>'conparentid','0')='0'
        ), idx AS (
            SELECT i.indexrelid, pg_catalog.format('%I.%I',n.nspname,c.relname) AS name,
                   pg_catalog.obj_description(i.indexrelid,'pg_class') AS comment,
                   NOT EXISTS (SELECT FROM cons WHERE cons.conindid=i.indexrelid AND cons.contype IN ('p','u','x'))
                      AND NOT c.relispartition AS standalone
              FROM t JOIN pg_catalog.pg_index i ON i.indrelid=t.oid AND i.indisvalid
              JOIN pg_catalog.pg_class c ON c.oid=i.indexrelid
              JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
        ),
        """;

    private static final String STATEMENTS = """
        lines(stage,ordinal,sql) AS (
            SELECT 1, seq.oid::bigint, pg_catalog.format('CREATE %sSEQUENCE %s AS %s %s',
                   CASE seq.relpersistence WHEN 'u' THEN 'UNLOGGED ' WHEN 't' THEN 'TEMPORARY ' ELSE '' END,
                   seq.name,seq.type,seq.options)
              FROM seq WHERE seq.deptype='a'
            UNION ALL
            SELECT 2, 0, 'CREATE '||t.persistence||t.kind||' '||t.name||
                   CASE WHEN t.relkind IN ('v','m') THEN
                       t.options||t.space||E' AS\\n'
                       ||pg_catalog.rtrim(pg_catalog.pg_get_viewdef(t.oid,false), E';\\n\\r ')
                       ||CASE WHEN t.relkind='m' AND NOT t.relispopulated THEN ' WITH NO DATA' ELSE '' END
                   ELSE
                       CASE WHEN t.relispartition THEN
                           ' PARTITION OF '||parents.names||' '||pg_catalog.pg_get_expr(t.relpartbound,t.oid)
                       ELSE
                           E' (\\n  '||COALESCE((SELECT pg_catalog.string_agg(definition,E',\\n  ' ORDER BY attnum)
                                               FROM cols WHERE attislocal),'')||E'\\n)'
                           ||COALESCE(' INHERITS ('||parents.names||')','') END
                       ||CASE WHEN t.relkind='p' THEN ' PARTITION BY '||pg_catalog.pg_get_partkeydef(t.oid)
                              ELSE '' END||t.options||t.space
                   END
              FROM t CROSS JOIN parents
            UNION ALL
            SELECT 3, seq.oid, pg_catalog.format('ALTER SEQUENCE %s OWNED BY %s.%I',seq.name,t.name,cols.attname)
              FROM t CROSS JOIN seq JOIN cols ON cols.attnum=seq.num WHERE seq.deptype='a'
            UNION ALL
            SELECT CASE WHEN c.contype='f' THEN 6 ELSE 4 END,c.oid,
                   pg_catalog.format('ALTER TABLE %s ADD CONSTRAINT %I %s',t.name,c.conname,c.definition)
              FROM t CROSS JOIN cons c
            UNION ALL
            SELECT 5, i.indexrelid, pg_catalog.pg_get_indexdef(i.indexrelid)
              FROM idx i WHERE i.standalone
            UNION ALL
            SELECT 7, 0, pg_catalog.format('COMMENT ON %s %s IS %L',t.kind,t.name,pg_catalog.obj_description(t.oid,'pg_class'))
              FROM t WHERE pg_catalog.obj_description(t.oid,'pg_class') IS NOT NULL
            UNION ALL
            SELECT 8, c.attnum, pg_catalog.format('COMMENT ON COLUMN %s.%I IS %L',t.name,c.attname,c.comment)
              FROM t CROSS JOIN cols c WHERE c.comment IS NOT NULL
            UNION ALL
            SELECT 9, c.oid, pg_catalog.format('COMMENT ON CONSTRAINT %I ON %s IS %L',c.conname,t.name,c.comment)
              FROM t CROSS JOIN cons c WHERE c.comment IS NOT NULL
            UNION ALL
            SELECT 10,i.indexrelid,pg_catalog.format('COMMENT ON INDEX %s IS %L',i.name,i.comment)
              FROM idx i WHERE i.comment IS NOT NULL
            UNION ALL
            SELECT 11,s.oid,pg_catalog.format('COMMENT ON SEQUENCE %s IS %L',s.name,pg_catalog.obj_description(s.oid,'pg_class'))
              FROM seq s WHERE pg_catalog.obj_description(s.oid,'pg_class') IS NOT NULL
        ), script AS (
            SELECT pg_catalog.string_agg(sql||';',E'\\n' ORDER BY stage,ordinal) AS ddl FROM lines
        )
        SELECT t.relkind, t.relrowsecurity, CASE WHEN pg_catalog.octet_length(script.ddl) <= ?::int
                                                THEN script.ddl END
          FROM t CROSS JOIN script
        """;

    static Reply definition(Metadata m) throws SQLException {
        if (m.db.conn.getMetaData().getDatabaseMajorVersion() < 10)
            throw new SQLFeatureNotSupportedException("系统目录 DDL 需要 PostgreSQL 10 或更高版本");
        Reply out = new Reply();
        m.select(CATALOG+STATEMENTS,rs -> {
            String kind = rs.getString(1);
            if (kind.equals("f"))
                throw new SQLFeatureNotSupportedException("外部表需要独立的远端服务器定义，未生成本地建表脚本");
            out.ddl = rs.getString(3);
            if (out.ddl == null || Wire.jsonBytes(out.ddl) > Wire.JSON_BUDGET)
                throw new SQLException("DDL 超出传输限制");
            out.nativeDDL = kind.equals("v") || kind.equals("m");
            out.message = out.nativeDDL
                ? "查询体由 PostgreSQL pg_get_viewdef 返回，创建语句、索引和注释由系统目录补全。"
                : "PostgreSQL 系统目录重建。使用服务器返回的类型、表达式、约束和索引定义。未包含数据、序列当前值、权限、触发器及行安全策略，请核对依赖和 search_path。";
            if (rs.getBoolean(2)) out.message += "源表已启用行级安全，发布前请单独恢复策略与启用状态。";
            return false;
        },m.schema,m.req.table,Integer.toString(Wire.JSON_BUDGET));
        if (out.ddl == null) throw new SQLException("未找到目标表或视图，请刷新对象列表","42P01");
        return out;
    }
}
