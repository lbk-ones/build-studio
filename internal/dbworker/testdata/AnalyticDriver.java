// Use the same Flight SQL path as the Doris driver. StarRocks still takes
// its MySQL-compatible path. No network or third-party classes are needed.
package org.apache.arrow.fixture;

import java.lang.reflect.*;
import java.sql.*;
import java.util.*;
import java.util.logging.Logger;
import javax.sql.rowset.*;

public final class AnalyticDriver implements Driver {
    private boolean doris;
    private String parent, database = "sales";
    private ResultSet inspection;

    private static <T> T proxy(Class<T> type, InvocationHandler handler) {
        return type.cast(Proxy.newProxyInstance(type.getClassLoader(),new Class<?>[]{type},handler));
    }

    @Override public Connection connect(String url, Properties props) {
        doris = url.endsWith(":doris");
        parent = doris ? "internal" : "default_catalog";
        return proxy(Connection.class,(c,method,args) -> switch (method.getName()) {
            case "createStatement" -> proxy(Statement.class,(s,op,params) -> switch (op.getName()) {
                case "executeQuery" -> query((String)params[0]);
                case "execute" -> {
                    String sql = (String)params[0];
                    if (doris && Set.of("SHOW FRONTENDS","SHOW BACKENDS","SHOW FULL PROCESSLIST",
                            "SHOW PROC \"/current_queries\"","SHOW PROC \"/statistic\"").contains(sql)) {
                        inspection = rows("command",new String[]{sql});
                        yield true;
                    }
                    if (sql.equals(doris ? "SWITCH `lake``x`" : "SET CATALOG `lake``x`")) {
                        parent = "lake`x";
                        database = null;
                    } else if (!sql.equals("INSERT INTO `lake``x`.`sales`.`orders` (`id`) VALUES (42)"))
                        throw new SQLException("Unexpected SQL: " + sql);
                    yield false;
                }
                case "getUpdateCount" -> 1;
                case "getResultSet" -> inspection;
                case "close","setFetchSize","setQueryTimeout" -> null;
                default -> throw new SQLFeatureNotSupportedException(op.getName());
            });
            case "getCatalog" -> "sales"; // Drivers can cache the connection's initial database.
            case "getMetaData" -> proxy(DatabaseMetaData.class,(m,op,params) -> switch (op.getName()) {
                case "getImportedKeys" -> rows("FK_NAME,PKTABLE_CAT,PKTABLE_SCHEM,PKTABLE_NAME,UPDATE_RULE,DELETE_RULE,KEY_SEQ,FKCOLUMN_NAME,PKCOLUMN_NAME",
                    new String[]{"parent_id","archive",null,"history","3","3","1","id","id"});
                default -> throw new SQLFeatureNotSupportedException(op.getName());
            });
            case "close" -> null;
            case "isClosed" -> false;
            default -> throw new SQLFeatureNotSupportedException(method.getName());
        });
    }

    private ResultSet query(String sql) throws SQLException {
        if (sql.equals(doris ? "SELECT CURRENT_CATALOG()" : "SELECT CATALOG()")) return rows("catalog",new String[]{parent});
        return switch (sql) {
            case "SELECT DATABASE()" -> rows("database",new String[]{database});
            case "SHOW VARIABLES LIKE 'version_comment'" -> rows("name,value",new String[]{"version_comment","4.1.0"});
            case "SHOW CATALOGS" -> doris
                ? rows("CatalogId,CatalogName",new String[]{"0",parent},new String[]{"1","lake`x"})
                : rows("Catalog,Type",new String[]{parent,"internal"},new String[]{"lake`x","Hive"});
            case "SHOW ROLES" -> rows("Name,Users,GlobalPrivs",new String[]{"reader","user","grant"});
            case "SHOW FUNCTIONS FROM `sales`" -> rows("Name",new String[]{"local_fn"});
            case "SHOW DATABASES FROM `lake``x`" -> rows("Database",new String[]{"sales"});
            case "SHOW FULL TABLES FROM `lake``x`.`sales`" -> rows("name,kind",new String[]{"orders","BASE TABLE"});
            case "SHOW CREATE TABLE `lake``x`.`sales`.`orders`" ->
                rows("name,ddl",new String[]{"orders","CREATE TABLE orders (id INT)"});
            case "SHOW CREATE TABLE `sales`.`archive_link`" ->
                rows("name,ddl",new String[]{"archive_link","CREATE TABLE archive_link (id INT)"});
            case "SHOW FULL COLUMNS FROM `lake``x`.`sales`.`orders`", "SHOW FULL COLUMNS FROM `sales`.`archive_link`" ->
                rows("Field,Type,Null,Key,Default",new String[]{"id","INT","NO","",null});
            case "SHOW INDEX FROM `lake``x`.`sales`.`orders`", "SHOW INDEX FROM `sales`.`archive_link`" ->
                rows("Key_name,Column_name");
            case "SELECT * FROM `lake``x`.`sales`.`orders`\nLIMIT 0, 2" -> rows("id",new String[]{"42"});
            default -> throw new IllegalStateException("Unexpected SQL: " + sql);
        };
    }

    private static ResultSet rows(String fields, String[]... rows) throws SQLException {
        CachedRowSet set = RowSetProvider.newFactory().createCachedRowSet();
        RowSetMetaDataImpl md = new RowSetMetaDataImpl();
        String[] names = fields.split(",");
        md.setColumnCount(names.length);
        for (int i=0;i<names.length;i++) {
            md.setColumnName(i+1,names[i]);
            md.setColumnLabel(i+1,names[i]);
            md.setColumnType(i+1,Types.VARCHAR);
            md.setColumnTypeName(i+1,"VARCHAR");
        }
        set.setMetaData(md);
        for (String[] row : rows) {
            set.moveToInsertRow();
            for (int i=0;i<row.length;i++) set.updateString(i+1,row[i]);
            set.insertRow();
            set.moveToCurrentRow();
            set.last();
        }
        set.beforeFirst();
        return set;
    }

    @Override public boolean acceptsURL(String url) { return url.startsWith("jdbc:fixture:"); }
    @Override public DriverPropertyInfo[] getPropertyInfo(String url, Properties props) { return new DriverPropertyInfo[0]; }
    @Override public int getMajorVersion() { return 1; }
    @Override public int getMinorVersion() { return 0; }
    @Override public boolean jdbcCompliant() { return false; }
    @Override public Logger getParentLogger() { return Logger.getGlobal(); }
}
