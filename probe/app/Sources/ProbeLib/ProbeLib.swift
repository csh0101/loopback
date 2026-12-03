public enum ProbeLib {
  public static func socketPathFits(_ path: String) -> Bool { path.utf8.count <= 103 }
}
