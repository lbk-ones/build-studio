import java.sql.*;
import java.util.*;

// SQL Server and Db2 have no SHOW CREATE TABLE. JDBC cannot describe
// identity options, computed expressions, filtered indexes or INCLUDE keys.
// Keep catalog-derived table scripts explicitly marked as reconstructions.
final class EnterpriseDefinition {
    private final Metadata m;
    private final DbSession db;
    private final String name;
    private final List<String> fields = new ArrayList<>(), indexes = new ArrayList<>(), comments = new ArrayList<>();
    private final Map<String,Key> keys = new LinkedHashMap<>();
    private int budget = Wire.JSON_BUDGET;

    private static final class Key {
        final String prefix, filter;
        final boolean constraint;
        final StringJoiner fields = new StringJoiner(", "), included = new StringJoiner(", ");
        Key(String prefix, boolean constraint, String filter) {
            this.prefix = prefix;
            this.constraint = constraint;
            this.filter = filter;
        }
        String definition() {
            String def = prefix + " (" + fields + ")";
            if (included.length()>0) def += " INCLUDE (" + included + ")";
            return filter == null ? def : def + " WHERE " + filter;
        }
    }

    EnterpriseDefinition(Metadata m) throws SQLException {
        this.m = m;
        db = m.db;
        name = db.qualified(m.catalog,m.schema,m.req.objectType.equals("INDEX") ? m.req.ownerTable : m.req.table);
    }

    String build() throws SQLException {
        if (db.engine.equals("sqlserver")) sqlServer();
        else db2();
        if (fields.isEmpty()) throw new SQLException("无法从系统目录读取字段，请检查元数据权限");
        for (Key key : keys.values()) {
            String def = key.definition();
            if (key.constraint) fields.add(def);
            else indexes.add(def);
        }
        Definition.foreignKeys(m,fields);
        StringBuilder script = new StringBuilder("CREATE TABLE ").append(name).append(" (\n  ")
            .append(String.join(",\n  ",fields)).append("\n);");
        for (String sql : indexes) script.append("\n").append(sql).append(';');
        for (String sql : comments) script.append("\n").append(sql).append(';');
        return script.toString();
    }

    private void account(String sql) throws SQLException {
        budget -= sql.length()+4;
        if (budget < 0) throw new SQLException("DDL 超出传输限制");
    }

    private void field(String text) throws SQLException {
        account(text);
        fields.add(text);
    }

    private void addKey(String id, String prefix, boolean constraint, String filter, String field, boolean included)
            throws SQLException {
        Key key = keys.get(id);
        if (key == null) {
            account(prefix);
            if (filter != null) account(filter);
            key = new Key(prefix,constraint,filter);
            keys.put(id,key);
        }
        account(field);
        (included ? key.included : key.fields).add(field);
    }

    private void sqlServer() throws SQLException {
        String sys = (m.catalog.isEmpty() ? "" : db.quote(m.catalog)+".")+"sys.";
        String from = " FROM "+sys+"tables t JOIN "+sys+"schemas s ON s.schema_id=t.schema_id ";
        String target = " WHERE s.name=? AND t.name=? ";
        m.select("SELECT c.name,ty.name,c.max_length,c.precision,c.scale,c.is_nullable,c.is_identity,"
            + "CONVERT(varchar(64),ic.seed_value),CONVERT(varchar(64),ic.increment_value),"
            + "c.is_computed,cc.definition,cc.is_persisted,dc.name,dc.definition,ty.is_user_defined,ts.name,"
            + "c.collation_name,c.is_rowguidcol,c.is_sparse"+from
            + "JOIN "+sys+"columns c ON c.object_id=t.object_id "
            + "JOIN "+sys+"types ty ON ty.user_type_id=c.user_type_id "
            + "JOIN "+sys+"schemas ts ON ts.schema_id=ty.schema_id "
            + "LEFT JOIN "+sys+"identity_columns ic ON ic.object_id=t.object_id AND ic.column_id=c.column_id "
            + "LEFT JOIN "+sys+"computed_columns cc ON cc.object_id=t.object_id AND cc.column_id=c.column_id "
            + "LEFT JOIN "+sys+"default_constraints dc ON dc.object_id=c.default_object_id "
            + target+"ORDER BY c.column_id",rs -> {
                String col = db.quote(rs.getString(1));
                if (rs.getBoolean(10)) {
                    String expression = rs.getString(11);
                    if (expression == null) throw new SQLException("缺少计算列定义，请检查 VIEW DEFINITION 权限");
                    field(col+" AS "+expression+(rs.getBoolean(12) ? " PERSISTED" : ""));
                    return true;
                }
                String type = rs.getString(2);
                if (rs.getBoolean(15)) type = db.quote(rs.getString(16))+"."+db.quote(type);
                else {
                    int bytes = rs.getInt(3);
                    type += switch(type.toLowerCase(Locale.ROOT)) {
                        case "varchar","char","binary","varbinary" -> bytes<0 ? "(MAX)" : "("+bytes+")";
                        case "nvarchar","nchar" -> bytes<0 ? "(MAX)" : "("+bytes/2+")";
                        case "decimal","numeric" -> "("+rs.getInt(4)+","+rs.getInt(5)+")";
                        case "datetime2","datetimeoffset","time" -> "("+rs.getInt(5)+")";
                        default -> "";
                    };
                }
                String def = col+" "+type;
                // T-SQL requires a bare collation token, not a delimited identifier.
                String collation = rs.getString(17);
                if (collation!=null) {
                    if (!collation.matches("[A-Za-z0-9_]+")) throw new SQLException("排序规则名称无效");
                    def += " COLLATE "+collation;
                }
                if (rs.getBoolean(7)) def += " IDENTITY("+rs.getString(8)+","+rs.getString(9)+")";
                if (rs.getBoolean(18)) def += " ROWGUIDCOL";
                if (rs.getBoolean(19)) def += " SPARSE";
                def += rs.getBoolean(6) ? " NULL" : " NOT NULL";
                if (rs.getString(14)!=null)
                    def += " CONSTRAINT "+db.quote(rs.getString(13))+" DEFAULT "+rs.getString(14);
                field(def);
                return true;
            },m.schema,m.req.table);
        m.select("SELECT k.name,k.definition"+from+"JOIN "+sys+"check_constraints k ON k.parent_object_id=t.object_id "
            + target+"ORDER BY k.name",rs -> {
                if (rs.getString(2)!=null) field("CONSTRAINT "+db.quote(rs.getString(1))+" CHECK "+rs.getString(2));
                return true;
            },m.schema,m.req.table);
        sqlServerIndexes(sys,m.req.table);
    }

    String sqlServerIndex() throws SQLException {
        String sys = (m.catalog.isEmpty() ? "" : db.quote(m.catalog)+".")+"sys.";
        sqlServerIndexes(sys,m.req.ownerTable);
        Key key = keys.get(db.quote(m.req.table));
        if (key == null) throw new SQLException("未找到该行存索引，请检查索引类型、所属表和权限");
        return (key.constraint ? "ALTER TABLE "+name+" ADD " : "") + key.definition();
    }

    private void sqlServerIndexes(String sys, String table) throws SQLException {
        String from = " FROM "+sys+"objects t JOIN "+sys+"schemas s ON s.schema_id=t.schema_id ";
        String target = " WHERE s.name=? AND t.name=? ";
        m.select("SELECT i.name,i.type,i.is_unique,i.is_primary_key,i.is_unique_constraint,i.filter_definition,"
            + "c.name,k.is_included_column,k.is_descending_key"+from
            + "JOIN "+sys+"indexes i ON i.object_id=t.object_id "
            + "JOIN "+sys+"index_columns k ON k.object_id=i.object_id AND k.index_id=i.index_id "
            + "JOIN "+sys+"columns c ON c.object_id=k.object_id AND c.column_id=k.column_id "
            + target+"AND i.type IN (1,2) AND i.is_hypothetical=0 AND (k.is_included_column=1 OR k.key_ordinal>0) "
            + "ORDER BY i.index_id,k.is_included_column,k.key_ordinal,k.index_column_id",rs -> {
                String key = db.quote(rs.getString(1));
                String kind = rs.getInt(2)==1 ? "CLUSTERED" : "NONCLUSTERED";
                boolean constraint = rs.getBoolean(4) || rs.getBoolean(5);
                String prefix = constraint
                    ? "CONSTRAINT "+key+(rs.getBoolean(4) ? " PRIMARY KEY " : " UNIQUE ")+kind
                    : "CREATE "+(rs.getBoolean(3) ? "UNIQUE " : "")+kind+" INDEX "+key+" ON "+name;
                addKey(key,prefix,constraint,rs.getString(6),db.quote(rs.getString(7))+
                    (rs.getBoolean(9) ? " DESC" : ""),rs.getBoolean(8));
                return true;
            },m.schema,table);
    }

    private void db2() throws SQLException {
        m.select("""
            SELECT c.COLNAME,c.TYPENAME,c.LENGTH,c.SCALE,c.NULLS,c.DEFAULT,c.IDENTITY,c.GENERATED,c.TEXT,
                   i.START,i.INCREMENT,i.MINVALUE,i.MAXVALUE,i.CYCLE,i.CACHE,i.ORDER,c.REMARKS,c.TYPESCHEMA
              FROM SYSCAT.COLUMNS c LEFT JOIN SYSCAT.COLIDENTATTRIBUTES i ON i.TABSCHEMA=c.TABSCHEMA
               AND i.TABNAME=c.TABNAME AND i.COLNAME=c.COLNAME
             WHERE c.TABSCHEMA=? AND c.TABNAME=? ORDER BY c.COLNO
            """,rs -> {
            String col = db.quote(rs.getString(1)), type = rs.getString(2);
            String schema = rs.getString(18).stripTrailing();
            if (!"SYSIBM".equals(schema)) type = db.quote(schema)+"."+db.quote(type);
            else type += switch(type) {
                case "VARCHAR","CHARACTER","CHAR","BINARY","VARBINARY","CLOB","BLOB","DBCLOB" ->
                    "("+rs.getInt(3)+")";
                case "DECIMAL","NUMERIC" -> "("+rs.getInt(3)+","+rs.getInt(4)+")";
                case "TIMESTAMP" -> "("+rs.getInt(4)+")";
                default -> "";
            };
            String def = col+" "+type+("N".equals(rs.getString(5)) ? " NOT NULL" : "");
            if ("Y".equals(rs.getString(7))) {
                def += ("A".equals(rs.getString(8)) ? " GENERATED ALWAYS" : " GENERATED BY DEFAULT")
                    +" AS IDENTITY (START WITH "+rs.getBigDecimal(10).toPlainString()
                    +" INCREMENT BY "+rs.getBigDecimal(11).toPlainString()
                    +" MINVALUE "+rs.getBigDecimal(12).toPlainString()
                    +" MAXVALUE "+rs.getBigDecimal(13).toPlainString()
                    +("Y".equals(rs.getString(14)) ? " CYCLE" : " NO CYCLE")
                    +(rs.getInt(15)>0 ? " CACHE "+rs.getInt(15) : " NO CACHE")
                    +("Y".equals(rs.getString(16)) ? " ORDER" : " NO ORDER")+")";
            } else if (rs.getString(9)!=null && "A".equals(rs.getString(8))) {
                def += " GENERATED ALWAYS "+rs.getString(9);
            } else if (rs.getString(6)!=null) def += " DEFAULT "+rs.getString(6);
            field(def);
            String comment = rs.getString(17);
            if (comment!=null && !comment.isEmpty()) {
                String sql = "COMMENT ON COLUMN "+name+"."+col+" IS '"+comment.replace("'","''")+"'";
                account(sql);
                comments.add(sql);
            }
            return true;
        },m.schema,m.req.table);
        m.select("SELECT CONSTNAME,TEXT FROM SYSCAT.CHECKS WHERE TABSCHEMA=? AND TABNAME=? AND TYPE='C' "
            +"ORDER BY CONSTNAME",rs -> {
                field("CONSTRAINT "+db.quote(rs.getString(1))+" CHECK ("+rs.getString(2)+")");
                return true;
            },m.schema,m.req.table);
        m.select("""
            SELECT k.CONSTNAME,k.TYPE,c.COLNAME FROM SYSCAT.TABCONST k JOIN SYSCAT.KEYCOLUSE c
                ON c.TABSCHEMA=k.TABSCHEMA AND c.TABNAME=k.TABNAME AND c.CONSTNAME=k.CONSTNAME
             WHERE k.TABSCHEMA=? AND k.TABNAME=? AND k.TYPE IN ('P','U')
             ORDER BY k.CONSTNAME,c.COLSEQ
            """,rs -> {
                String key = db.quote(rs.getString(1));
                addKey(key,"CONSTRAINT "+key+("P".equals(rs.getString(2)) ? " PRIMARY KEY" : " UNIQUE"),
                    true,null,db.quote(rs.getString(3)),false);
                return true;
            },m.schema,m.req.table);
        m.select("""
            SELECT i.INDSCHEMA,i.INDNAME,i.UNIQUERULE,c.COLNAME,c.COLORDER,c.TEXT
              FROM SYSCAT.INDEXES i JOIN SYSCAT.INDEXCOLUSE c ON c.INDSCHEMA=i.INDSCHEMA AND c.INDNAME=i.INDNAME
             WHERE i.TABSCHEMA=? AND i.TABNAME=? AND i.SYSTEM_REQUIRED=0 AND i.INDEXTYPE IN ('REG','CLUS')
             ORDER BY i.INDNAME,c.COLSEQ
            """,rs -> {
                String index = db.quote(rs.getString(1))+"."+db.quote(rs.getString(2));
                String col = rs.getString(6)!=null ? rs.getString(6) : db.quote(rs.getString(4));
                addKey(index,"CREATE "+("U".equals(rs.getString(3)) ? "UNIQUE " : "")+"INDEX "+index+" ON "+name,
                    false,null,col+("D".equals(rs.getString(5)) ? " DESC" : ""),"I".equals(rs.getString(5)));
                return true;
            },m.schema,m.req.table);
    }
}
