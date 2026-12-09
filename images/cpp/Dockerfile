# C++: GCC 16.2, with <bits/stdc++.h> precompiled, which halves the compile
# time. The header is built with the flags that change what it compiles to
# (the C++ standard, -O0 and _GLIBCXX_ASSERTIONS), which must match the C++
# compile command in languages.json. If they don't, g++ ignores it and reads
# the header as usual.
FROM gcc:16.2.0
RUN mkdir -p /opt/pch/bits \
  && echo '#include <bits/stdc++.h>' > /opt/pch/stdc++.h \
  && g++ -std=gnu++23 -O0 -D_GLIBCXX_ASSERTIONS -x c++-header /opt/pch/stdc++.h -o /opt/pch/bits/stdc++.h.gch
