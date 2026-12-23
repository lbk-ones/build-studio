import java.lang.reflect.Proxy;
import java.sql.*;
import java.util.*;

// Test both sides of release boundaries without requiring a server per release.
final class MetadataChecks {
    private static void check(String engine, int major, int minor, String kind, boolean expected) {
        Set<String> kinds = new LinkedHashSet<>(List.of("TABLE","VIEW",kind));
        MetadataAdapter.forEngine(engine).filterVersion(kinds,major,minor);
        Set<String> remaining = expected ? Set.of("TABLE","VIEW",kind) : Set.of("TABLE","VIEW");
        if (!kinds.equals(remaining))
            throw new AssertionError(engine+" "+major+"."+minor+": expected "+remaining+", got "+kinds);
    }

    private static void checkReported(String engine, String version, String kind, boolean expected) {
        String[] candidates = {"TABLE",kind};
        Set<String> kinds = MetadataAdapter.forEngine(engine).discover(new DbSession(),candidates,version);
        if (!kinds.equals(expected ? Set.of("TABLE",kind) : Set.of("TABLE")))
            throw new AssertionError(engine+" "+version+": "+kinds);
    }

    // A JDBC driver may list only base tables and implement just one routine
    // catalog. No routines need to exist for that operation to be supported.
    private static void partialDriver() {
        var loader = MetadataChecks.class.getClassLoader();
        Iterator<String> rows = List.of("BASE TABLE").iterator();
        DatabaseMetaData driver = (DatabaseMetaData) Proxy.newProxyInstance(loader,
            new Class<?>[]{DatabaseMetaData.class}, (proxy,method,args) -> switch (method.getName()) {
                case "supportsSchemasInTableDefinitions", "supportsSchemasInDataManipulation" -> false;
                case "getTableTypes", "getProcedures" -> Proxy.newProxyInstance(loader,
                    new Class<?>[]{ResultSet.class}, (result,op,params) -> switch (op.getName()) {
                        case "next" -> method.getName().equals("getTableTypes") && rows.hasNext();
                        case "getString" -> rows.next();
                        case "close" -> null;
                        default -> throw new SQLFeatureNotSupportedException();
                    });
                default -> throw new SQLFeatureNotSupportedException();
            });
        DbSession db = new DbSession();
        db.conn = (Connection) Proxy.newProxyInstance(loader, new Class<?>[]{Connection.class},
            (proxy,method,args) -> {
                if (method.getName().equals("getMetaData")) return driver;
                throw new SQLFeatureNotSupportedException();
            });
        String[] candidates = {"TABLE","VIEW","FUNCTION","PROCEDURE","BUILTIN TYPE"};
        Set<String> kinds = MetadataAdapter.forEngine("generic").discover(db,candidates,"");
        if (!kinds.equals(Set.of("TABLE","PROCEDURE")))
            throw new AssertionError("partial JDBC catalog: "+kinds);
        if (MetadataAdapter.schemaSupported(driver))
            throw new AssertionError("schema-less JDBC driver advertised schemas");
    }

    // A missing catalog should affect only its own folder. Zero rows still
    // indicate a valid source when the probe succeeds.
    private static void optionalCatalogs() {
        var loader = MetadataChecks.class.getClassLoader();
        DbSession db = new DbSession();
        db.conn = (Connection) Proxy.newProxyInstance(loader, new Class<?>[]{Connection.class},
            (proxy,method,args) -> {
                if (!method.getName().equals("createStatement")) throw new SQLFeatureNotSupportedException();
                return Proxy.newProxyInstance(loader, new Class<?>[]{Statement.class}, (stmt,operation,params) -> {
                    if (operation.getName().equals("close")) return null;
                    if (!operation.getName().equals("executeQuery") || !params[0].toString().contains("system.disks"))
                        throw new SQLException("access denied");
                    return Proxy.newProxyInstance(loader, new Class<?>[]{ResultSet.class},
                        (rows,op,values) -> op.getName().equals("next") ? false : null);
                });
            });
        String[] candidates = {"TABLE","DICTIONARY","FUNCTION","DISK"};
        Set<String> kinds = MetadataAdapter.forEngine("clickhouse").discover(db,candidates,"21.9.4");
        if (!kinds.equals(Set.of("TABLE","DISK"))) throw new AssertionError("optional catalogs: "+kinds);
        kinds = MetadataAdapter.forEngine("trino").discover(db,new String[]{"TABLE","NODE","FUNCTION"},"");
        if (!kinds.equals(Set.of("TABLE"))) throw new AssertionError("denied catalogs: "+kinds);
    }

    private static void relationKinds() {
        MetadataAdapter adapter = MetadataAdapter.forEngine("h2");
        Set<String> kinds = Set.of("TABLE","VIEW");
        for (String type : List.of("GLOBAL TEMPORARY","LOCAL TEMPORARY","SYSTEM TABLE","EXTERNAL TABLE","FOREIGN TABLE"))
            if (!adapter.relationKind(type,kinds).equals("TABLE"))
                throw new AssertionError("missing table classification: "+type);
        for (String type : List.of("INDEX","SEQUENCE","SYNONYM"))
            if (!adapter.relationKind(type,kinds).isEmpty())
                throw new AssertionError("not a relation: "+type);
        if (!adapter.relationKind("FOREIGN TABLE",Set.of("TABLE","FOREIGN TABLE")).equals("FOREIGN TABLE"))
            throw new AssertionError("lost explicit foreign table capability");
    }

    public static void main(String[] args) {
        check("postgresql",9,0,"FOREIGN TABLE",false);
        check("postgresql",9,1,"FOREIGN TABLE",true);
        check("postgresql",9,0,"EXTENSION",false);
        check("postgresql",9,1,"EXTENSION",true);
        check("postgresql",9,2,"MATERIALIZED VIEW",false);
        check("postgresql",9,3,"MATERIALIZED VIEW",true);
        check("postgresql",10,9,"PROCEDURE",false);
        check("postgresql",11,0,"PROCEDURE",true);
        check("postgresql",0,0,"PROCEDURE",true);
        check("mariadb",10,2,"SEQUENCE",false);
        check("mariadb",10,3,"SEQUENCE",true);
        checkReported("mysql","5.0","EVENT",false);
        checkReported("mysql","5.1.5","EVENT",false);
        checkReported("mysql","5.1.6","EVENT",true);
        checkReported("tidb","3.0.0","SEQUENCE",false);
        checkReported("tidb","v4.0.0","SEQUENCE",true);
        checkReported("starrocks","2.5.20","ROLE",false);
        checkReported("starrocks","3.0.0","ROLE",true);
        checkReported("starrocks","unknown","ROLE",true);
        checkReported("clickhouse","21.9.6.24","FUNCTION",false);
        checkReported("clickhouse","21.10.3.9","FUNCTION",true);
        checkReported("clickhouse","unknown","FUNCTION",true);
        check("sqlserver",10,0,"SEQUENCE",false);
        check("sqlserver",11,0,"SEQUENCE",true);
        check("hive",2,3,"MATERIALIZED VIEW",false);
        check("hive",3,0,"MATERIALIZED VIEW",true);
        partialDriver();
        optionalCatalogs();
        relationKinds();
    }
}
