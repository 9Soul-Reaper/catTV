package com.mujian.app;

import org.json.JSONArray;
import org.json.JSONObject;

/**
 * Legacy open-cinema catalog. The bundled demo films were removed: the app now
 * ships without any built-in titles and gets everything from the curated
 * public source list. The class is kept as an empty shell so older call sites
 * degrade gracefully instead of crashing.
 */
public final class Builtin {
    private Builtin() {}

    public static final String KEY = "obscura";
    public static final String NAME = "catTV";

    public static JSONArray homeSections() { return new JSONArray(); }

    public static JSONObject browse(String cat) throws Exception {
        throw new Exception("没有内置片库");
    }

    public static JSONObject detail(String id) { return null; }

    public static JSONArray search(String q) { return new JSONArray(); }

    public static String artAsset(String name, boolean wide) { return null; }
}
